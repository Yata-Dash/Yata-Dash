// Package config owns config.json: loading, atomic saving, and concurrency.
//
// Concurrency contract: the Manager holds the only in-memory
// copy of the config behind a mutex. Callers get deep-ish snapshots and apply
// mutations through Manager methods. Nothing ever re-reads the file from disk
// during normal operation, so concurrent goroutines can never race a reload.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/Yata-Dash/Yata-Dash/internal/fsperm"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// Manager provides synchronised access to the application config.
type Manager struct {
	mu        sync.RWMutex
	path      string
	backupDir string
	cfg       models.Config
}

// Open loads (or creates) the config file at path.
func Open(path string) (*Manager, error) {
	m := &Manager{path: path, backupDir: filepath.Join(filepath.Dir(path), "backups")}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		m.cfg = defaultConfig()
		seedDefaultAlertRules(&m.cfg.Notifications)
		normalizeDigest(&m.cfg.Notifications.Digest)
		normalizeClientDown(&m.cfg.Notifications.ClientDown)
		if err := m.saveLocked(); err != nil {
			return nil, fmt.Errorf("create config: %w", err)
		}
	case err != nil:
		return nil, fmt.Errorf("read config: %w", err)
	default:
		if err := json.Unmarshal(data, &m.cfg); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		if migrated := m.normalizeLoaded(); migrated {
			if err := m.saveLocked(); err != nil {
				return nil, fmt.Errorf("save config after migration: %w", err)
			}
		}
	}
	return m, nil
}

// normalizeLoaded migrates a config read at startup or imported, reporting
// whether it needs writing back. Shared so an import matches a restart.
func (m *Manager) normalizeLoaded() bool {
	m.applyDefaults()
	migrated := migrateTrackerTypes(m.cfg.Trackers)
	// A hostname stored before the check tightened would fail validation on
	// the way back in, and UpdateSettings validates the WHOLE settings
	// object — so one bad entry from an older build would block every
	// unrelated settings change, with no way to remove it from the page it
	// was blocking. Dropping it on load costs nothing (it could never have
	// matched a real request) and unsticks the install.
	if dropped := pruneAllowedHosts(&m.cfg.Settings); dropped {
		migrated = true
	}
	if migrateOldNotificationShapes(&m.cfg.Notifications) {
		migrated = true
	}
	// Runs once per install per BATCH: seedDefaultAlertRules is a no-op
	// once the version counter has caught up, so this costs an extra write
	// only on the first load after a batch is added. Uses the loaded config's
	// counter, so starter rules it deleted stay deleted.
	if m.cfg.Notifications.SeedVersion < seedVersion {
		seedDefaultAlertRules(&m.cfg.Notifications)
		migrated = true
	}
	// Always, not just when seeding: a fully seeded config can still lack the
	// centre, leaving every rule with nowhere to record.
	if ensureInAppDestination(&m.cfg.Notifications) {
		migrated = true
	}
	return migrated
}

// renamedTrackerTypes maps retired type keys to their replacements, for
// configs written before a type was renamed. Without this a stored type that
// no longer exists resolves to nothing and the tracker silently stops
// collecting — the failure mode is invisible, so it is worth migrating rather
// than asking every user to notice and re-pick.
var renamedTrackerTypes = map[string]string{
	// "gazelle" was only ever Anthelion's api.php grammar — we adopted it as a
	// generic base before learning that Gazelle forks each invent their own.
	// The later Gazelle trackers went to their own types, leaving this one
	// describing exactly the Anthelion/Nebulance family it now names.
	"gazelle": "gazelle_antneb",
}

// migrateTrackerTypes rewrites retired type keys in place, reporting whether
// anything changed. A tracker with a def takes its type from that def anyway;
// this fixes the stored value so the UI, the type picker and any def-less
// tracker agree with it.
func migrateTrackerTypes(trackers []models.Tracker) bool {
	changed := false
	for i := range trackers {
		if to, ok := renamedTrackerTypes[trackers[i].Type]; ok {
			trackers[i].Type = to
			changed = true
		}
	}
	return changed
}

// seedVersion is how many seeding batches exist. Bump it when adding one.
//
//	1 — promotions/demotions, target met, ratio approaching minimum
//	2 — login required soon, API key expiring
//	3 — no new rules: routes existing rules to the notification centre, which
//	    became a destination (an explicit destination list now means "only
//	    these", so a rule naming a webhook would otherwise stop recording)
//	4 — daily scrape limit reached, session cookie expired (both were header
//	    banners dismissed to sessionStorage, so they never stayed dismissed)
//	5 — pinned path requirements met
//	6 — new hit and run
//	7 — Prowlarr stopped using a tracker
const seedVersion = 7

// countWebhooks counts the destinations that actually send somewhere, i.e.
// everything except the built-in notification centre.
func countWebhooks(n *models.NotificationConfig) int {
	count := 0
	for _, d := range n.Destinations {
		if !d.IsInApp() {
			count++
		}
	}
	return count
}

// ensureInAppDestination keeps the notification centre in the destination
// list, reporting whether it changed anything. It is a stored destination like
// any other, so the rule editor and ResolveDestinations need no special case,
// and turning the centre off is disabling it. Deleted, it comes back (a config
// edited by hand must not leave alerts with nowhere to go); disabled, it stays
// disabled.
func ensureInAppDestination(n *models.NotificationConfig) bool {
	for i, d := range n.Destinations {
		if d.ID == models.InAppDestinationID {
			changed := false
			if d.Type != models.InAppDestinationType {
				n.Destinations[i].Type = models.InAppDestinationType
				changed = true
			}
			if d.Name == "" {
				n.Destinations[i].Name = "Notification centre"
				changed = true
			}
			return changed
		}
	}
	// Prepended: it is the destination that always exists, and the one a new
	// user should see before they have configured anything.
	n.Destinations = append([]models.NotifyDestination{{
		ID:      models.InAppDestinationID,
		Name:    "Notification centre",
		Type:    models.InAppDestinationType,
		Enabled: true,
	}}, n.Destinations...)
	return true
}

// seedDefaultAlertRules brings an install's seeded rules up to seedVersion,
// running only the batches it has not had. It runs on every load and does
// nothing once the counter has caught up. Deleting a seeded rule sticks: the
// counter advances whether or not a batch added anything.
//
// Batch 1 seeds only an install with no webhooks and no rules: a user who has
// built their own setup doesn't need starter rules in it. Later batches apply
// to every install: their fields didn't exist before, so nobody could have
// written those rules themselves. A rule on a field a tracker doesn't report
// never fires.
func seedDefaultAlertRules(n *models.NotificationConfig) {
	ensureInAppDestination(n)
	if n.SeedVersion < 1 {
		// Webhooks, not destinations: the notification centre is always present
		// now, so counting every destination would make an untouched install
		// look configured and skip this batch entirely.
		if countWebhooks(n) == 0 && len(n.Rules) == 0 {
			n.Rules = append(n.Rules,
				models.AlertRule{
					ID:      newRuleID(),
					Name:    "Promotions & demotions",
					Enabled: true,
					Match:   "any",
					Conditions: []models.Condition{
						{Field: "promoted", Op: "is_true"},
						{Field: "demoted", Op: "is_true"},
					},
				},
				models.AlertRule{
					ID:         newRuleID(),
					Name:       "Target met",
					Enabled:    true,
					Match:      "all",
					Conditions: []models.Condition{{Field: "target_met", Op: "is_true"}},
				},
				models.AlertRule{
					ID:           newRuleID(),
					Name:         "Ratio approaching minimum",
					Enabled:      true,
					Match:        "all",
					Conditions:   []models.Condition{{Field: "ratio_min_eta_days", Op: "lte", Value: "14"}},
					CooldownMins: 1440,
				},
			)
		}
		n.SeedVersion = 1
	}
	if n.SeedVersion < 2 {
		// Seven days for the login warning, because a notification the day
		// before is useless to someone away from home; fourteen for a key,
		// because replacing one needs a visit to the tracker rather than just
		// a login. Both get the day-long cooldown the ratio guard has: these
		// stay true for days, and the point is a reminder, not a stream.
		n.Rules = append(n.Rules,
			models.AlertRule{
				ID:           newRuleID(),
				Name:         "Login required soon",
				Enabled:      true,
				Match:        "all",
				Conditions:   []models.Condition{{Field: "login_days_remaining", Op: "lte", Value: "7"}},
				CooldownMins: 1440,
			},
			models.AlertRule{
				ID:           newRuleID(),
				Name:         "API key expiring",
				Enabled:      true,
				Match:        "all",
				Conditions:   []models.Condition{{Field: "api_key_expiry_days", Op: "lte", Value: "14"}},
				CooldownMins: 1440,
			},
		)
		n.SeedVersion = 2
	}
	if n.SeedVersion < 3 {
		// The notification centre becomes a destination, so a rule can go
		// in-app only, webhook only, or both.
		//
		// Existing rules that NAME a webhook are the whole reason this is a
		// migration. Before this, recording was unconditional — they went to
		// their webhook AND the centre. Under the destination model an explicit
		// list means "only these", so without appending the centre they would
		// silently stop being recorded. A rule that picked nothing already
		// means "everywhere" and needs no edit.
		for i := range n.Rules {
			if len(n.Rules[i].Destinations) > 0 &&
				!slices.Contains(n.Rules[i].Destinations, models.InAppDestinationID) {
				n.Rules[i].Destinations = append(n.Rules[i].Destinations, models.InAppDestinationID)
			}
		}
		n.SeedVersion = 3
	}
	if n.SeedVersion < 4 {
		// Both were header banners dismissed to sessionStorage, so they
		// reappeared every session and were re-dismissed forever. A day's
		// cooldown: each stays true for hours, and the point is a reminder.
		n.Rules = append(n.Rules,
			models.AlertRule{
				ID:           newRuleID(),
				Name:         "Daily scrape limit reached",
				Enabled:      true,
				Match:        "all",
				Conditions:   []models.Condition{{Field: "scrape_limited", Op: "is_true"}},
				CooldownMins: 1440,
			},
			models.AlertRule{
				ID:           newRuleID(),
				Name:         "Session cookie expired",
				Enabled:      true,
				Match:        "all",
				Conditions:   []models.Condition{{Field: "cookie_expired", Op: "is_true"}},
				CooldownMins: 1440,
			},
		)
		n.SeedVersion = 4
	}
	if n.SeedVersion < 5 {
		// Fires only for a pinned path, and only on the transition to every
		// requirement met — the one moment on a path that is actually news.
		n.Rules = append(n.Rules, models.AlertRule{
			ID:         newRuleID(),
			Name:       "Pinned path requirements met",
			Enabled:    true,
			Match:      "all",
			Conditions: []models.Condition{{Field: "pathway_ready", Op: "is_true"}},
		})
		n.SeedVersion = 5
	}
	if n.SeedVersion < 6 {
		// Once for each rise in a tracker's hit and run count.
		n.Rules = append(n.Rules, models.AlertRule{
			ID:         newRuleID(),
			Name:       "New hit and run",
			Enabled:    true,
			Match:      "all",
			Conditions: []models.Condition{{Field: "hit_and_runs_rose", Op: "is_true"}},
		})
		n.SeedVersion = 6
	}
	if n.SeedVersion < 7 {
		// Six hours, as Prowlarr's own warning has: a shorter break ends by
		// itself. Without Prowlarr it never fires. In the notification centre
		// alone, so that nobody's webhook starts sending something new.
		n.Rules = append(n.Rules, models.AlertRule{
			ID:           newRuleID(),
			Name:         "Prowlarr stopped using a tracker",
			Enabled:      true,
			Match:        "all",
			Conditions:   []models.Condition{{Field: "prowlarr_failing_hours", Op: "gte", Value: "6"}},
			Destinations: []string{models.InAppDestinationID},
			CooldownMins: 1440,
		})
		n.SeedVersion = 7
	}
}

// migrateOldNotificationShapes moves two replaced fields into their
// replacements, reporting whether it changed anything. It runs on load,
// import and every save, so the rest of the code reads only the current
// shape. Each part goes six months after the release that replaced the field:
//
//   - an alert rule's single tracker_id, replaced by tracker_ids before
//     2026-07-08: remove after 2027-01-08
//   - seeded_default_rules, replaced by seed_version on 2026-09-03 (set means
//     batch 1 has run, and nothing after it): remove after 2027-03-03
func migrateOldNotificationShapes(n *models.NotificationConfig) bool {
	changed := false
	for i := range n.Rules {
		r := &n.Rules[i]
		if r.TrackerID == "" {
			continue
		}
		if len(r.TrackerIDs) == 0 {
			r.TrackerIDs = []string{r.TrackerID}
		}
		r.TrackerID = ""
		changed = true
	}
	if n.SeededDefaultRules {
		if n.SeedVersion == 0 {
			n.SeedVersion = 1
		}
		n.SeededDefaultRules = false
		changed = true
	}
	return changed
}

// newRuleID mints a random ID for a seeded rule — same shape as the IDs the
// /api/notifications handler assigns to rules saved without one.
func newRuleID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func defaultConfig() models.Config {
	return models.Config{
		Server:   models.ServerConfig{Host: "0.0.0.0", Port: 8420},
		Trackers: []models.Tracker{},
		Settings: models.DefaultSettings(),
	}
}

// applyDefaults fills zero values that must never be zero.
func (m *Manager) applyDefaults() {
	if m.cfg.Server.Host == "" {
		m.cfg.Server.Host = "0.0.0.0"
	}
	if m.cfg.Server.Port == 0 {
		m.cfg.Server.Port = 8420
	}
	if m.cfg.Settings.ScrapeIntervalMinutes < 60 {
		m.cfg.Settings.ScrapeIntervalMinutes = 60
	}
	if m.cfg.Settings.QUIEnabledInstances == nil {
		m.cfg.Settings.QUIEnabledInstances = []int{}
	}
	if m.cfg.Trackers == nil {
		m.cfg.Trackers = []models.Tracker{}
	}
	normalizeBackup(&m.cfg.Settings)
	normalizeDigest(&m.cfg.Notifications.Digest)
	normalizeClientDown(&m.cfg.Notifications.ClientDown)
}

// normalizeClientDown switches the notice on where it was never set, for the
// notification centre alone: it needs no setting up, and disturbs nobody.
func normalizeClientDown(c *models.ClientDownConfig) {
	if c.Enabled == nil {
		on := true
		c.Enabled, c.Destinations = &on, []string{models.InAppDestinationID}
	}
	if c.Destinations == nil {
		c.Destinations = []string{}
	}
}

// normalizeDigest defaults the weekly digest schedule to Monday 09:00 the
// first time an install loads it — detected by every field still being at
// its Go zero value (slices can't join a == struct comparison, so this is
// checked field-by-field rather than against a literal models.DigestConfig{}).
// Once the user has touched Alerts at all (even just to enable it, or pick a
// destination) at least one field is non-zero and this never fires again.
func normalizeDigest(dig *models.DigestConfig) {
	if !dig.Enabled && dig.Weekday == 0 && dig.Hour == 0 &&
		len(dig.Destinations) == 0 && dig.LastSentAt == 0 && len(dig.LastReadyTargets) == 0 {
		dig.Weekday = 1
		dig.Hour = 9
	}
	// Out-of-range values (hand-edited or imported) reset to that field's
	// default rather than wrap; digestDueAt would never see them arrive.
	if dig.Weekday < 0 || dig.Weekday > 6 {
		dig.Weekday = 1
	}
	if dig.Hour < 0 || dig.Hour > 23 {
		dig.Hour = 9
	}
}

// normalizeBackup applies safe defaults/bounds to the backup settings.
func normalizeBackup(s *models.Settings) {
	switch s.BackupFrequency {
	case "daily", "weekly", "monthly":
		// ok
	default:
		s.BackupFrequency = "weekly"
	}
	if s.BackupKeep <= 0 {
		s.BackupKeep = 5
	}
	if s.BackupKeep > 99 {
		s.BackupKeep = 99
	}
}

// Snapshot returns a copy of the full config.
func (m *Manager) Snapshot() models.Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.copyLocked()
}

// Server returns the server config.
func (m *Manager) Server() models.ServerConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.Server
}

// Settings returns a copy of the settings.
func (m *Manager) Settings() models.Settings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return copySettings(m.cfg.Settings)
}

// Trackers returns a copy of all trackers.
func (m *Manager) Trackers() []models.Tracker {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return copyTrackers(m.cfg.Trackers)
}

// Tracker returns the tracker with the given id.
func (m *Manager) Tracker(id string) (models.Tracker, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, t := range m.cfg.Trackers {
		if t.ID == id {
			return copyTracker(t), true
		}
	}
	return models.Tracker{}, false
}

// AddTracker appends a tracker and persists. If the save fails, nothing
// changes.
func (m *Manager) AddTracker(t models.Tracker) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.cfg.Trackers
	// Clip: the append gets its own array, so old stays exactly as it was.
	m.cfg.Trackers = append(slices.Clip(old), copyTracker(t))
	if err := m.saveLocked(); err != nil {
		m.cfg.Trackers = old
		return err
	}
	return nil
}

// UpdateTracker changes the tracker with matching ID via the mutate callback.
// mutate gets a copy: if the save fails, nothing changes. An unknown id
// returns an error wrapping ErrTrackerNotFound.
func (m *Manager) UpdateTracker(id string, mutate func(*models.Tracker)) error {
	_, err := m.EditTracker(id, func(t *models.Tracker) error {
		mutate(t)
		return nil
	})
	return err
}

// ErrTrackerNotFound is EditTracker's error for an id no tracker has.
var ErrTrackerNotFound = errors.New("tracker not found")

// EditTracker changes the tracker with the given id under the lock, so a check
// in mutate sees what is stored now and not a copy read earlier. mutate gets a
// copy: if it returns an error, or the save fails, nothing changes. Returns the
// tracker as saved.
func (m *Manager) EditTracker(id string, mutate func(*models.Tracker) error) (models.Tracker, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.cfg.Trackers {
		if m.cfg.Trackers[i].ID != id {
			continue
		}
		t := copyTracker(m.cfg.Trackers[i])
		if err := mutate(&t); err != nil {
			return models.Tracker{}, err
		}
		old := m.cfg.Trackers[i]
		m.cfg.Trackers[i] = t
		if err := m.saveLocked(); err != nil {
			m.cfg.Trackers[i] = old
			return models.Tracker{}, err
		}
		return copyTracker(t), nil
	}
	return models.Tracker{}, fmt.Errorf("%w: %q", ErrTrackerNotFound, id)
}

// DeleteTracker removes a tracker by id. If the save fails, nothing changes;
// an unknown id returns an error wrapping ErrTrackerNotFound.
func (m *Manager) DeleteTracker(id string) error {
	_, err := m.RemoveTracker(id)
	return err
}

// RemoveTracker is DeleteTracker returning the tracker exactly as it was
// removed, read under the same lock, so putting it back can't undo an edit
// saved since the caller last read it.
func (m *Manager) RemoveTracker(id string) (models.Tracker, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.cfg.Trackers {
		if m.cfg.Trackers[i].ID == id {
			old := m.cfg.Trackers
			// On a clone: deleting in place would shift old's elements.
			m.cfg.Trackers = slices.Delete(slices.Clone(old), i, i+1)
			if err := m.saveLocked(); err != nil {
				m.cfg.Trackers = old
				return models.Tracker{}, err
			}
			return copyTracker(old[i]), nil
		}
	}
	return models.Tracker{}, fmt.Errorf("%w: %q", ErrTrackerNotFound, id)
}

// Notifications returns a copy of the notification config (destinations + rules).
func (m *Manager) Notifications() models.NotificationConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return copyNotifications(m.cfg.Notifications)
}

// fillNotificationDefaults runs on every write: empty lists rather than null,
// and the notification centre always present. A save that dropped the centre
// would leave rules resolving to nothing with no visible cause; its Enabled
// state is kept, so turning it off still works.
func fillNotificationDefaults(n *models.NotificationConfig) {
	if n.Destinations == nil {
		n.Destinations = []models.NotifyDestination{}
	}
	if n.Rules == nil {
		n.Rules = []models.AlertRule{}
	}
	if n.Digest.Destinations == nil {
		n.Digest.Destinations = []string{}
	}
	migrateOldNotificationShapes(n)
	ensureInAppDestination(n)
	normalizeClientDown(&n.ClientDown)
}

// PatchNotifications changes the stored notification config in place, under
// the lock, so an edit lands on what is stored now and not on a copy read
// earlier. mutate gets a copy: if it returns an error, or the save fails,
// nothing changes. Returns the config as saved.
func (m *Manager) PatchNotifications(mutate func(*models.NotificationConfig) error) (models.NotificationConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := copyNotifications(m.cfg.Notifications)
	if err := mutate(&n); err != nil {
		return models.NotificationConfig{}, err
	}
	fillNotificationDefaults(&n)
	old := m.cfg.Notifications
	m.cfg.Notifications = n
	if err := m.saveLocked(); err != nil {
		m.cfg.Notifications = old
		return models.NotificationConfig{}, err
	}
	return copyNotifications(n), nil
}

// UpdateNotifications replaces the notification config and persists. If the
// save fails, nothing changes.
func (m *Manager) UpdateNotifications(n models.NotificationConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// An alerts file, or a page from before there was such a notice, doesn't
	// mention it: that leaves it as it is.
	stored := copyNotifications(m.cfg.Notifications).ClientDown
	if n.ClientDown.Enabled == nil {
		n.ClientDown = stored
	}
	n.ClientDown.Down = stored.Down
	fillNotificationDefaults(&n)
	// Carried forward so a save can never re-trigger seeding — the editor sends
	// the whole config back, and a client that omits the counter would
	// otherwise re-inject every starter rule the user has deleted.
	if n.SeedVersion < m.cfg.Notifications.SeedVersion {
		n.SeedVersion = m.cfg.Notifications.SeedVersion
	}
	// Digest send history is server-owned: take it from the live config under
	// this lock, or a send since the caller's read would be rolled back.
	n.Digest.LastSentAt = m.cfg.Notifications.Digest.LastSentAt
	n.Digest.LastReadyTargets = append([]string(nil), m.cfg.Notifications.Digest.LastReadyTargets...)
	old := m.cfg.Notifications
	m.cfg.Notifications = n
	if err := m.saveLocked(); err != nil {
		m.cfg.Notifications = old
		return err
	}
	return nil
}

// UpdateDigestState persists only the weekly digest's server-maintained
// fields (LastSentAt/LastReadyTargets) after a send — used instead of
// UpdateNotifications so it never round-trips the whole client-shaped
// NotificationConfig (which would clobber destinations/rules edited
// concurrently in another tab).
func (m *Manager) UpdateDigestState(lastSentAt int64, lastReadyTargets []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	dg := &m.cfg.Notifications.Digest
	oldAt, oldReady := dg.LastSentAt, dg.LastReadyTargets
	dg.LastSentAt = lastSentAt
	dg.LastReadyTargets = append([]string(nil), lastReadyTargets...)
	if err := m.saveLocked(); err != nil {
		dg.LastSentAt, dg.LastReadyTargets = oldAt, oldReady
		return err
	}
	return nil
}

// UpdateClientDown stores which torrent clients a notice is out for, and
// nothing else (see UpdateDigestState).
func (m *Manager) UpdateClientDown(down []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := &m.cfg.Notifications.ClientDown
	old := c.Down
	c.Down = append([]string(nil), down...)
	if err := m.saveLocked(); err != nil {
		c.Down = old
		return err
	}
	return nil
}

func copyNotifications(n models.NotificationConfig) models.NotificationConfig {
	// make (not append-to-nil) so empty marshals as [] rather than null.
	out := models.NotificationConfig{
		Destinations: make([]models.NotifyDestination, len(n.Destinations)),
		Rules:        make([]models.AlertRule, len(n.Rules)),
		SeedVersion:  n.SeedVersion,
		Digest:       n.Digest,
		ClientDown:   n.ClientDown,
	}
	copy(out.Destinations, n.Destinations)
	for i, r := range n.Rules {
		r.Conditions = append([]models.Condition(nil), r.Conditions...)
		r.Destinations = append([]string(nil), r.Destinations...)
		r.TrackerIDs = append([]string(nil), r.TrackerIDs...)
		out.Rules[i] = r
	}
	out.Digest.Destinations = append([]string(nil), n.Digest.Destinations...)
	out.Digest.LastReadyTargets = append([]string(nil), n.Digest.LastReadyTargets...)
	if n.ClientDown.Enabled != nil {
		on := *n.ClientDown.Enabled
		out.ClientDown.Enabled = &on
	}
	out.ClientDown.Destinations = append([]string{}, n.ClientDown.Destinations...)
	out.ClientDown.Down = append([]string(nil), n.ClientDown.Down...)
	return out
}

// UpdateSettings replaces the settings (server config untouched) and persists.
// It is for code that owns the whole object (tests, migrations). Anything
// changing a few fields of the live settings uses PatchSettings, so that a
// write never carries back values someone else changed since it read them.
func (m *Manager) UpdateSettings(s models.Settings) error {
	cleaned, err := CleanAllowedHosts(s.AllowedHosts)
	if err != nil {
		return err
	}
	s.AllowedHosts = cleaned
	m.mu.Lock()
	defer m.mu.Unlock()
	normalizeSettings(&s)
	prev := m.cfg.Settings
	m.cfg.Settings = s
	if err := m.saveLocked(); err != nil {
		m.cfg.Settings = prev
		return err
	}
	return nil
}

// ErrInvalidSettings wraps a patch the settings rules refuse (a bad hostname,
// or the mutate func's own complaint), as opposed to a failure to save.
var ErrInvalidSettings = errors.New("invalid settings")

// PatchSettings changes the settings in one locked step: mutate gets a private
// copy of the current settings, the result is checked, normalised and saved,
// and before/after are the exact states either side of this write. A mutate
// error or a refused hostname list (both wrapped in ErrInvalidSettings) or a
// failed save leaves the settings as they were. mutate must not call back
// into the Manager.
func (m *Manager) PatchSettings(mutate func(*models.Settings) error) (before, after models.Settings, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	prev := m.cfg.Settings
	draft := copySettings(prev)
	if err := mutate(&draft); err != nil {
		return before, after, fmt.Errorf("%w: %w", ErrInvalidSettings, err)
	}
	cleaned, err := CleanAllowedHosts(draft.AllowedHosts)
	if err != nil {
		return before, after, fmt.Errorf("%w: %w", ErrInvalidSettings, err)
	}
	draft.AllowedHosts = cleaned
	normalizeSettings(&draft)
	m.cfg.Settings = draft
	if err := m.saveLocked(); err != nil {
		m.cfg.Settings = prev
		return before, after, err
	}
	return copySettings(prev), copySettings(draft), nil
}

// normalizeSettings applies the floors and defaults every settings write gets.
func normalizeSettings(s *models.Settings) {
	if s.ScrapeIntervalMinutes < 60 {
		s.ScrapeIntervalMinutes = 60
	}
	if s.QUIEnabledInstances == nil {
		s.QUIEnabledInstances = []int{}
	}
	if s.QUISeedsizeMode != "missing" && s.QUISeedsizeMode != "prefer" {
		s.QUISeedsizeMode = "off"
	}
	normalizeBackup(s)
}

// CleanAllowedHosts tidies and checks a Settings.AllowedHosts list on its way
// into the config, whatever wrote it.
//
// It lives here, at the config layer, rather than in the settings HTTP handler
// because there are two write paths and the handler is only one of them: a
// config IMPORT also replaces the whole settings object, so validating at the
// handler left importing a crafted config as a way around this check.
//
// The wildcard is refused on purpose. Turning the host check off altogether is
// a deployment decision, and requiring --allowed-hosts or YATA_ALLOWED_HOSTS
// for it means it takes access to the machine rather than just a browser
// session — so the one setting that can disable a security control cannot be
// flipped by anything holding a session, including by feeding it a config file.
//
// Values that are plainly not hostnames are rejected rather than silently
// ignored: pasting a whole URL is the obvious mistake, and a list that quietly
// does nothing is worse than an error saying why.
// pruneAllowedHosts drops stored hostnames that are no longer accepted,
// reporting whether anything went. Used on load only: user input goes through
// CleanAllowedHosts, which refuses rather than silently discards.
func pruneAllowedHosts(s *models.Settings) bool {
	kept := make([]string, 0, len(s.AllowedHosts))
	for _, h := range s.AllowedHosts {
		h = strings.TrimSpace(h)
		if h == "" || h == "*" || len(h) > maxHostLen || !validHostname(h) {
			continue
		}
		kept = append(kept, h)
	}
	// Contents, not just the count: kept holds TRIMMED values, so a stored
	// " yata.example.com " survives the loop and would be reported as
	// unchanged, leaving the untrimmed value in the config forever.
	if slices.Equal(kept, s.AllowedHosts) {
		return false
	}
	if len(kept) == 0 {
		kept = nil
	}
	s.AllowedHosts = kept
	return true
}

// The DNS limit for a fully-qualified name. A cap belongs here because the
// value is stored and compared on every request, not because a long name is
// dangerous.
const maxHostLen = 253

// validHostname reports whether h contains only what a host entry may contain.
//
// Wider than a bare DNS name on purpose, because hostAllowed compares entries
// through hostOnly: "box.example.com:8420" and "[::1]" are both legitimate
// here and normalise at compare time. Underscores are not valid in DNS but do
// appear in container and internal names. Everything else — semicolons,
// quotes, angle brackets, slashes, whitespace — is refused: it can never match
// a real Host header, so storing it only ever means something went in that
// should not have.
func validHostname(h string) bool {
	for _, r := range h {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '-' || r == '_':
		case r == ':' || r == '[' || r == ']': // port suffix, IPv6 literal
		default:
			return false
		}
	}
	return true
}

func CleanAllowedHosts(in []string) ([]string, error) {
	var out []string
	for _, h := range in {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		if h == "*" {
			return nil, errors.New("the \"*\" wildcard can only be set with --allowed-hosts " +
				"or YATA_ALLOWED_HOSTS, not from the dashboard or an imported config")
		}
		// An allowlist, not a list of things to ban. The previous check named a
		// handful of characters a URL would contain, which let anything else
		// through — a semicolon, a quote, a script tag — and stored it as a
		// hostname that could never match a real request. Nothing outside a
		// hostname's own alphabet has any business here, and refusing it at
		// the config layer means an imported config cannot smuggle it in
		// either.
		if len(h) > maxHostLen {
			return nil, fmt.Errorf("that hostname is too long — %d characters, the maximum is %d", len(h), maxHostLen)
		}
		if !validHostname(h) {
			return nil, fmt.Errorf("%q is not a hostname — use just the name, e.g. yata.example.com", h)
		}
		out = append(out, h)
	}
	return out, nil
}

// Reset restores a fresh default config (no trackers, default settings, no
// notifications) while preserving the server host/port so the app stays
// reachable. Used by the login-reset recovery flow.
func (m *Manager) Reset() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.cfg
	m.cfg = defaultConfig()
	m.cfg.Server = old.Server
	if err := m.saveLocked(); err != nil {
		m.cfg = old
		return err
	}
	return nil
}

// HardenFile tightens config.json to 0600. Every save already writes it
// private (CreateTemp makes the file 0600 and the rename keeps that), but one
// written by an older version or copied in by hand stays as loose as it
// arrived until the next save — which may be days away.
func (m *Manager) HardenFile() error {
	return fsperm.File(m.path)
}

// saveLocked writes the config, all or nothing (see writeDurable).
// Caller must hold the write lock (or be in Open before publishing).
func (m *Manager) saveLocked() error {
	data, err := json.MarshalIndent(m.cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.path), 0o755); err != nil {
		return err
	}
	return writeDurable(m.path, data)
}

func (m *Manager) copyLocked() models.Config {
	c := m.cfg
	c.Trackers = copyTrackers(m.cfg.Trackers)
	c.Settings = copySettings(m.cfg.Settings)
	return c
}

// copySettings is a copy that shares no memory with s. Its slices and *bool
// fields would otherwise alias the live config, so a caller editing its copy
// (or json-decoding a patch onto it, which writes through a non-nil pointer)
// would change the stored settings without the lock.
func copySettings(s models.Settings) models.Settings {
	s.AllowedHosts = slices.Clone(s.AllowedHosts)
	s.QUIEnabledInstances = slices.Clone(s.QUIEnabledInstances)
	s.PathwayFavorites = slices.Clone(s.PathwayFavorites)
	s.PathwayNotInterested = slices.Clone(s.PathwayNotInterested)
	if s.PathwayPins != nil {
		pins := make([]models.PathwayPin, len(s.PathwayPins))
		for i, p := range s.PathwayPins {
			pins[i] = models.PathwayPin{Hops: slices.Clone(p.Hops)}
		}
		s.PathwayPins = pins
	}
	v := reflect.ValueOf(&s).Elem()
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		if f.Kind() == reflect.Pointer && !f.IsNil() && f.CanSet() {
			c := reflect.New(f.Type().Elem())
			c.Elem().Set(f.Elem())
			f.Set(c)
		}
	}
	return s
}

func copyTrackers(in []models.Tracker) []models.Tracker {
	out := make([]models.Tracker, len(in))
	for i, t := range in {
		out[i] = copyTracker(t)
	}
	return out
}

func copyTracker(t models.Tracker) models.Tracker {
	t.Targets = maps.Clone(t.Targets)
	t.TargetDeadlines = maps.Clone(t.TargetDeadlines)
	t.ManualStats = maps.Clone(t.ManualStats)
	return t
}
