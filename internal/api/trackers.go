package api

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Yata-Dash/Yata-Dash/internal/config"
	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/netguard"
	"github.com/Yata-Dash/Yata-Dash/internal/scrape"
	"github.com/Yata-Dash/Yata-Dash/internal/stats"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

const maskedKey = "••••••••"

// storedSecretFollows reports whether a credential stored for oldURL may stay
// with newURL: only on the same origin, else "change the URL, leave the key
// masked" sends the key to any host. An unchanged string always follows, so an
// unparseable stored URL keeps its key; a changed one fails closed.
func storedSecretFollows(oldURL, newURL string) bool {
	oldURL, newURL = strings.TrimSpace(oldURL), strings.TrimSpace(newURL)
	return oldURL == newURL || netguard.SameOriginStr(oldURL, newURL)
}

// resolveMaskedSecret keeps the stored secret for a mask only while the URL
// keeps its origin; any other sent value, "" included, is taken as given.
func resolveMaskedSecret(sent, stored, newURL, storedURL string) string {
	if sent != maskedKey {
		return sent
	}
	if storedSecretFollows(storedURL, newURL) {
		return stored
	}
	return ""
}

// MoveTrackers gives every tracker whose site has moved its new address (see
// CurrentURL). The key and cookie stay: to its def it is the same site.
func MoveTrackers(d *Deps) {
	for _, t := range d.Cfg.Trackers() {
		to := d.Reg.CurrentURL(t.URL)
		if to == t.URL {
			continue
		}
		if err := d.Cfg.UpdateTracker(t.ID, func(tr *models.Tracker) { tr.URL = d.Reg.CurrentURL(tr.URL) }); err != nil {
			d.logWarnf("tracker: could not move %s (%s) to %s: %v", trackerLabel(d, t), t.ID, to, err)
			continue
		}
		d.logInfof("tracker: %s (%s) has moved from %s to %s", trackerLabel(d, t), t.ID, t.URL, to)
	}
}

// moveURL does the same for an address sent in a request, such as a form left
// open since before the move.
func moveURL(d *Deps, u *string) {
	if u != nil {
		*u = d.Reg.CurrentURL(*u)
	}
}

func registerTrackers(r chi.Router, d *Deps) {
	r.Get("/trackers", listTrackers(d))
	r.Post("/trackers", createTracker(d))
	r.Put("/trackers/{id}", updateTracker(d))
	r.Delete("/trackers/{id}", deleteTracker(d))
	r.Post("/trackers/{id}/test", testTracker(d))
	r.Post("/trackers/{id}/detect", detectTrackerType(d))
	r.Post("/trackers/{id}/logged-in", recordLogin(d))
	r.Get("/trackers/test-status", testStatusAll(d))
	r.Post("/trackers/test-adhoc", testAdhocTracker(d))
}

// toView converts a Tracker into its safe public representation, enriched
// with def-derived metadata. An opted-out tracker's is only what its bare row
// in Settings → Trackers needs: a name to say why it went, and to delete it by.
func toView(d *Deps, t models.Tracker) models.TrackerView {
	if entry, opted := d.Reg.OptOut(t.URL); opted {
		return models.TrackerView{ID: t.ID, Name: trackerLabel(d, t), OptedOut: true, OptOutNote: entry.Note}
	}
	// The page measures group targets against what the definition says now,
	// the same as alerts and the digest (see resolvedTargets).
	t = withResolvedTargets(d, t)
	v := models.TrackerView{
		ID:                       t.ID,
		Name:                     t.Name,
		URL:                      t.URL,
		Type:                     t.Type,
		Enabled:                  t.Enabled,
		HasKey:                   strings.TrimSpace(t.APIKey) != "",
		HasSession:               strings.TrimSpace(t.SessionCookie) != "",
		Username:                 t.Username,
		Targets:                  t.Targets,
		TargetGroup:              t.TargetGroup,
		TargetDeadlines:          t.TargetDeadlines,
		JoinDate:                 t.JoinDate,
		LastLoginAt:              t.LastLoginAt,
		ManualStats:              t.ManualStats,
		MinScrapeIntervalMinutes: t.MinScrapeIntervalMinutes,
		MaxScrapesPerDay:         t.MaxScrapesPerDay,
		AutoInterval:             t.AutoInterval,
		APIOnly:                  t.APIOnly,
		MockScenario:             t.MockScenario,
	}
	if v.Targets == nil {
		v.Targets = map[string]string{}
	}
	if v.TargetDeadlines == nil {
		v.TargetDeadlines = map[string]string{}
	}
	if v.ManualStats == nil {
		v.ManualStats = map[string]string{}
	}
	if v.HasKey {
		v.APIKeyMasked = maskedKey
	}
	typeKey := t.Type
	v.DefApproval = defs.ApprovalUnknown // manual trackers: nobody signed off
	var customAPI *defs.CustomAPI        // def's custom API, for requiredFieldsFor
	ownSecondRank := false               // the def names one, even a blank one
	if td, ok := d.Reg.TrackerByURL(t.URL); ok {
		v.DefKey = td.Key
		v.Abbr = td.Abbr
		v.DefApproval = td.ApprovalStatus()
		v.DefApprovalNote = td.ApprovalNote()
		typeKey = td.Type
		if v.Name == "" {
			v.Name = td.Name
		}
		if td.Rules != nil {
			v.MinRatio = td.Rules.MinRatio
			v.MinSeedDays = td.Rules.MinSeedDays
			v.MinSeedHours = td.Rules.MinSeedHours
			v.MinSeedDaysEpisode = td.Rules.MinSeedDaysEpisode
			v.MinSeedDaysSeason = td.Rules.MinSeedDaysSeason
			v.MaxLoginGapDays = td.Rules.MaxLoginGapDays
			v.LoginImmuneFromGroup = td.Rules.LoginImmuneFromGroup
			v.RuleNote = td.Rules.Note
		}
		// Assigned only when set: a nil pointer in an interface is not nil,
		// and would reach the page as "second_rank": null.
		ownSecondRank = td.SecondRank != nil
		if ownSecondRank && strings.TrimSpace(td.SecondRank.Field) != "" {
			v.SecondRank = td.SecondRank
		}
	}
	// The effective API description: the tracker def's own block over its
	// type's shared one, so a family member inherits the endpoint and field
	// map while keeping its own key hint.
	customAPI = d.Reg.ResolveCustomAPI(t.URL, t.Type)
	if tt, ok := d.Reg.Type(typeKey); ok {
		v.TypeLabel = tt.Label
		// A type's second rank, for its trackers whose def names none (or
		// that have no def at all). A def's own replaces it whole, so a blank
		// one turns the badge off.
		if !ownSecondRank && tt.SecondRank != nil && strings.TrimSpace(tt.SecondRank.Field) != "" {
			v.SecondRank = tt.SecondRank
		}
		// Fields the def's API already provides aren't required from the user
		// (e.g. HUNO's member_since → join_date).
		v.RequiredFields = requiredFieldsFor(tt.API.RequiredFields, customAPI)
		v.APIKeyHint = tt.API.APIKeyHint // type default…
	}
	if customAPI != nil && customAPI.APIKeyHint != "" {
		v.APIKeyHint = customAPI.APIKeyHint // …overridden per tracker
	}
	if td, ok := d.Reg.TrackerByURL(t.URL); ok {
		v.Capabilities = buildCapabilityView(d, td, groupsFor(d, td, t.ID))
	}
	rs := d.Reg.ResolveScrape(t.URL, t.Type)
	v.SupportsHTMLScrape = !rs.SkipHTMLScrape && !rs.DisableScraping
	v.ScrapeDisabledByTracker = rs.DisableScraping
	v.NoAPI = d.Reg.APIKind(t.URL, t.Type) == "none" && !rs.Retired
	if spec, retired := d.Reg.Retired(t.URL); retired {
		v.Retired = true
		v.RetiredDate = spec.Date
		v.RetiredNote = spec.Note
	}
	v.TrackerMinInterval = rs.MinIntervalMinutes
	v.TrackerMaxPerDay = rs.MaxScrapesPerDay
	v.ProfileURL = profileURL(d, t, rs)
	return v
}

// profileURL builds the user's profile page link. Path-based types (Unit3D)
// substitute the username; ID-based types (gazelle's /user.php?id=N) substitute
// the user_id captured from the API into the merged stats. When a required
// substitution value is unavailable, fall back to the tracker base URL.
func profileURL(d *Deps, t models.Tracker, rs defs.ResolvedScrape) string {
	if strings.TrimSpace(t.URL) == "" {
		return ""
	}
	base := strings.TrimRight(t.URL, "/")
	path := rs.ProfilePath
	if path == "" {
		return base
	}
	// ID-based profile URLs need the user_id stat (fetched from the API).
	if strings.Contains(path, "{id}") {
		uid := mergedString(d, t.ID, "user_id")
		if uid == "" {
			return base
		}
		path = strings.ReplaceAll(path, "{id}", uid)
	}
	if strings.Contains(path, "{username}") {
		if strings.TrimSpace(t.Username) == "" {
			return base
		}
		path = strings.ReplaceAll(path, "{username}", t.Username)
	}
	return base + path
}

// mergedString reads one merged stat field as a trimmed string ("" if absent).
func mergedString(d *Deps, trackerID, field string) string {
	if d == nil || d.Stats == nil {
		return ""
	}
	merged, err := d.Stats.Merged(trackerID)
	if err != nil {
		return ""
	}
	return mergedFieldString(merged, field)
}

func listTrackers(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		trackers := d.Cfg.Trackers()
		out := make([]models.TrackerView, 0, len(trackers))
		for _, t := range trackers {
			out = append(out, toView(d, t))
		}
		jsonOK(w, out)
	}
}

// trackerPayload is the create/update request body.
type trackerPayload struct {
	Name                     *string            `json:"name"`
	URL                      *string            `json:"url"`
	Type                     *string            `json:"type"`
	APIKey                   *string            `json:"api_key"`
	SessionCookie            *string            `json:"session_cookie"`
	Username                 *string            `json:"username"`
	Enabled                  *bool              `json:"enabled"`
	MinScrapeIntervalMinutes *int               `json:"min_scrape_interval_minutes"`
	MaxScrapesPerDay         *int               `json:"max_scrapes_per_day"`
	AutoInterval             *bool              `json:"auto_interval"`
	APIOnly                  *bool              `json:"api_only"`
	Targets                  *map[string]string `json:"targets"`
	TargetGroup              *string            `json:"target_group"`
	TargetDeadlines          *map[string]string `json:"target_deadlines"`
	MockScenario             *string            `json:"mock_scenario"`
	JoinDate                 *string            `json:"join_date"`
	ManualStats              *map[string]string `json:"manual_stats"`
	// ExpectedURL is the address the edit form showed. Never stored: an update
	// carrying a new key or cookie is refused if the tracker has since moved to
	// another origin (see errOriginMoved).
	ExpectedURL *string `json:"expected_url"`
}

// trackerWriteError answers a tracker write the config refused: 404 for an id
// no tracker has, otherwise a 500 whose cause goes to the log, not the reply.
// Either way the config is as it was before the write.
func trackerWriteError(d *Deps, w http.ResponseWriter, id string, err error) {
	if errors.Is(err, config.ErrTrackerNotFound) {
		jsonError(w, err.Error(), http.StatusNotFound)
		return
	}
	var opted optedOutError
	if errors.As(err, &opted) {
		jsonStatus(w, http.StatusForbidden, map[string]any{"error": opted.Error(), "opt_out": opted.entry})
		return
	}
	d.logWarnf("tracker: saving %s failed: %v", id, err)
	jsonError(w, "could not save the tracker", http.StatusInternalServerError)
}

// errOriginMoved refuses a typed key or cookie meant for an address the
// tracker no longer has: another tab moved it to another origin, and storing
// the secret would send it there on the next refresh.
var errOriginMoved = errors.New("this tracker's address was changed elsewhere since the form was opened; nothing was saved — reopen it and enter the key or cookie again")

// sendsNewSecret reports whether p carries a key or cookie the user typed, as
// opposed to the mask (unchanged) or "" (clear).
func sendsNewSecret(p trackerPayload) bool {
	typed := func(s *string) bool { return s != nil && *s != maskedKey && strings.TrimSpace(*s) != "" }
	return typed(p.APIKey) || typed(p.SessionCookie)
}

func createTracker(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var p trackerPayload
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		if p.URL == nil || strings.TrimSpace(*p.URL) == "" {
			jsonError(w, "url is required", http.StatusBadRequest)
			return
		}
		moveURL(d, p.URL)
		if err := validateTrackerPayload(&p); err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Respect tracker opt-outs: sites on the opt-out list have asked not
		// to be supported by this app and cannot be added.
		if err := refuseOptedOut(d, *p.URL); err != nil {
			trackerWriteError(d, w, "", err)
			return
		}
		t := models.Tracker{
			ID:      newID(),
			URL:     strings.TrimRight(strings.TrimSpace(*p.URL), "/"),
			Enabled: true,
			Targets: map[string]string{},
		}
		// Default name/type from the def registry when the URL matches.
		approval := defs.ApprovalUnknown
		if td, ok := d.Reg.TrackerByURL(t.URL); ok {
			t.Name = td.Name
			t.Type = td.Type
			approval = td.ApprovalStatus()
		}
		applyPayload(&t, p)
		if t.Type == "" {
			// No definition matched and the caller named no type — most often a
			// Prowlarr/Jackett import of a tracker Yata doesn't know. Guessing
			// UNIT3D here made every such tracker claim to be one, which is
			// what a PTP import looked like in the wild. Park it as
			// undefined and let the user pick.
			t.Type = models.TypeUnknown
		}
		if t.Name == "" {
			t.Name = t.URL
		}
		applyScrapeDefault(d, &t, approval, p.APIOnly != nil)
		clampTrackerScrape(d, &t)
		if err := d.Cfg.AddTracker(t); err != nil {
			trackerWriteError(d, w, t.ID, err)
			return
		}
		syncManualLayer(d, t)
		d.logInfof("tracker: added %s (%s, type %s)", trackerLabel(d, t), t.ID, t.Type)
		jsonStatus(w, http.StatusCreated, toView(d, t))
	}
}

// applyScrapeDefault decides whether a NEWLY added tracker starts API-only.
//
// Scraping a tracker is something its staff should have agreed to, and for a
// site with no def nobody has ever asked — which is exactly the case for a
// manual add or a Prowlarr/Jackett import of a tracker Yata doesn't know. So
// the default is API only, and the user turns scraping on themselves once
// they have read that tracker's rules. A def whose approval is still unknown
// or merely pending gets the same treatment: "we haven't asked yet" and "we
// have no def" are the same position from the tracker's side.
//
// A DEFAULT, not a lock — an explicit api_only in the request always wins, and
// the toggle stays live in Edit. The flag that genuinely cannot be overridden
// is scrape.disable_scraping, which records an operator's actual refusal.
// Types that architecturally cannot scrape are left alone: an API-only flag on
// a manual or demo tracker implies traffic that never happens.
func applyScrapeDefault(d *Deps, t *models.Tracker, approval string, explicit bool) {
	if explicit {
		return
	}
	switch approval {
	case defs.ApprovalApproved, defs.ApprovalInformal:
		return // staff said yes
	}
	rs := d.Reg.ResolveScrape(t.URL, t.Type)
	if rs.SkipHTMLScrape || rs.DisableScraping {
		return
	}
	t.APIOnly = true
}

func updateTracker(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		var p trackerPayload
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		if err := validateTrackerPayload(&p); err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		moveURL(d, p.URL)
		moveURL(d, p.ExpectedURL)
		t, err := d.Cfg.EditTracker(id, func(t *models.Tracker) error {
			if err := refuseOptedOut(d, t.URL); err != nil {
				return err
			}
			// Checked against what is stored now, under the same lock as the
			// write, so no move can land between the check and the save.
			if p.ExpectedURL != nil && sendsNewSecret(p) && !storedSecretFollows(*p.ExpectedURL, t.URL) {
				return errOriginMoved
			}
			applyPayload(t, p)
			// A tracker Yata has a definition for takes its type from that
			// definition. The type picker is only offered for undefined
			// trackers, so a type arriving for a defined one is either a stale
			// form or a hand-made request — either way the def wins.
			if td, ok := d.Reg.TrackerByURL(t.URL); ok && td.Type != "" {
				t.Type = td.Type
			}
			clampTrackerScrape(d, t)
			return nil
		})
		if errors.Is(err, errOriginMoved) {
			jsonError(w, err.Error(), http.StatusConflict)
			return
		}
		if err != nil {
			trackerWriteError(d, w, id, err)
			return
		}
		syncManualLayer(d, t)
		// A pending test result (tested unsaved credentials, see testTracker)
		// graduates to the official cached result only if what was just saved
		// matches what was tested — otherwise it's discarded as stale.
		promoteOrDiscardPendingTest(d, t)
		d.logInfof("tracker: updated %s (%s)", trackerLabel(d, t), t.ID)
		jsonOK(w, toView(d, t))
	}
}

// loginPayload is the body of POST /trackers/{id}/logged-in. Both fields are
// optional: an empty body records "now", which is the whole point of the
// button.
type loginPayload struct {
	// At overrides the recorded time (RFC3339). An explicit empty string
	// CLEARS the record — a mistaken tap would otherwise be uncorrectable
	// until the deadline passed, which is a poor trade for a one-click action.
	At *string `json:"at"`
}

// resolveLoginTime turns a login payload into the timestamp to store.
// Returns the RFC3339 value, whether this is a CLEAR, and any input error.
//
//	no At          → now (the button's normal case)
//	At: ""         → clear the record
//	At: <RFC3339>  → that time, if it is not in the future
//
// The future check is the one that matters. A login dated ahead of now reads
// as a deadline further away than it really is, so of the two ways to be wrong
// it is the one that HIDES a warning — and this feature exists to not hide
// them. A minute of slack absorbs ordinary clock skew between browser and
// server without letting anything meaningful through.
func resolveLoginTime(p loginPayload, now time.Time) (string, bool, error) {
	if p.At == nil {
		return now.UTC().Format(time.RFC3339), false, nil
	}
	raw := strings.TrimSpace(*p.At)
	if raw == "" {
		return "", true, nil
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return "", false, errors.New("at must be an RFC3339 timestamp")
	}
	if parsed.After(now.Add(time.Minute)) {
		return "", false, errors.New("at cannot be in the future")
	}
	return parsed.UTC().Format(time.RFC3339), false, nil
}

// POST /api/trackers/{id}/logged-in — record that the user logged in.
//
// Yata never observes a login and never should; this only ever stores what the
// user said (see issue #32). The stored value feeds the last_login stat at the
// manual layer's ordinary priority, so a tracker that reports its own login
// time always wins and this fills in for the ones that don't.
func recordLogin(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		var p loginPayload
		// A body is optional — no body at all means "now" — but "optional" has
		// to be decided by DECODING, not by Content-Length. A chunked request
		// reports -1, which the old length check read as "no body": a clear
		// ({"at":""}) would then have silently recorded a login instead of
		// removing one, which is the exact opposite of what was asked. io.EOF
		// is the empty body; anything else is malformed and says so.
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil && !errors.Is(err, io.EOF) {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		at, cleared, err := resolveLoginTime(p, time.Now())
		if err != nil {
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		t, err := saveLogin(d, id, at)
		if err != nil {
			trackerWriteError(d, w, id, err)
			return
		}
		if cleared {
			d.logInfof("tracker: cleared recorded login for %s (%s)", trackerLabel(d, t), t.ID)
		}
		jsonOK(w, toView(d, t))
	}
}

// saveLogin stores a login time the user or their script reported ("" clears
// it) and returns the tracker as saved.
func saveLogin(d *Deps, id, at string) (models.Tracker, error) {
	t, err := d.Cfg.EditTracker(id, func(t *models.Tracker) error {
		t.LastLoginAt = at
		return refuseOptedOut(d, t.URL)
	})
	if err != nil {
		return models.Tracker{}, err
	}
	syncManualLayer(d, t)
	if at != "" {
		d.logInfof("tracker: recorded login for %s (%s) at %s", trackerLabel(d, t), t.ID, at)
	}
	return t, nil
}

// applyPayload merges a payload into a tracker. The masked API key sentinel
// means "unchanged"; an empty string means "clear it".
// A move to another origin clears a masked or absent key/cookie.
func applyPayload(t *models.Tracker, p trackerPayload) {
	storedURL := t.URL
	if p.Name != nil {
		t.Name = strings.TrimSpace(*p.Name)
	}
	if p.URL != nil && strings.TrimSpace(*p.URL) != "" {
		t.URL = strings.TrimRight(strings.TrimSpace(*p.URL), "/")
	}
	if p.Type != nil && *p.Type != "" {
		t.Type = *p.Type
	}
	keepStored := storedSecretFollows(storedURL, t.URL)
	switch {
	case p.APIKey != nil && *p.APIKey != maskedKey:
		t.APIKey = strings.TrimSpace(*p.APIKey)
	case !keepStored:
		t.APIKey = ""
	}
	switch {
	case p.SessionCookie != nil && *p.SessionCookie != maskedKey:
		t.SessionCookie = strings.TrimSpace(*p.SessionCookie)
	case !keepStored:
		t.SessionCookie = ""
	}
	if p.Username != nil {
		t.Username = strings.TrimSpace(*p.Username)
	}
	if p.Enabled != nil {
		t.Enabled = *p.Enabled
	}
	if p.MinScrapeIntervalMinutes != nil {
		v := *p.MinScrapeIntervalMinutes
		if v < 0 {
			v = 0
		}
		t.MinScrapeIntervalMinutes = v
	}
	if p.MaxScrapesPerDay != nil {
		v := *p.MaxScrapesPerDay
		if v < 0 {
			v = 0
		}
		t.MaxScrapesPerDay = v
	}
	if p.AutoInterval != nil {
		t.AutoInterval = *p.AutoInterval
	}
	if p.APIOnly != nil {
		t.APIOnly = *p.APIOnly
	}
	if p.Targets != nil {
		t.Targets = *p.Targets // canonicalised by validateTrackerPayload
	}
	if p.TargetGroup != nil {
		t.TargetGroup = *p.TargetGroup
	}
	if p.TargetDeadlines != nil {
		t.TargetDeadlines = *p.TargetDeadlines
	}
	if p.MockScenario != nil {
		t.MockScenario = *p.MockScenario
	}
	if p.JoinDate != nil {
		t.JoinDate = strings.TrimSpace(*p.JoinDate)
	}
	if p.ManualStats != nil {
		t.ManualStats = *p.ManualStats // canonicalised by validateTrackerPayload
	}
	sanitizeTargetDeadlines(t)
}

// sanitizeTargetDeadlines drops a deadline whose target field has no value
// (removed target, stale entry from an earlier edit) and any "days" (account
// age) entry that arrives despite the editors never offering one — reaching
// an age by a date isn't something the user controls. Runs after every
// payload apply so a direct API call can't smuggle either past the UI.
func sanitizeTargetDeadlines(t *models.Tracker) {
	for key := range t.TargetDeadlines {
		if key == "days" || strings.TrimSpace(t.Targets[key]) == "" {
			delete(t.TargetDeadlines, key)
		}
	}
}

// clampTrackerScrape is a backstop for the per-tracker min interval: a non-zero
// user value can never be stored below the effective floor (max of the 60-min
// hard floor and the def operator's requested minimum). The frontend also
// blocks this, but a direct API call must not be able to undercut it.
func clampTrackerScrape(d *Deps, t *models.Tracker) {
	if t.MinScrapeIntervalMinutes <= 0 {
		return
	}
	floor := scrape.HardFloorMinutes
	if rs := d.Reg.ResolveScrape(t.URL, t.Type); rs.MinIntervalMinutes > floor {
		floor = rs.MinIntervalMinutes
	}
	if t.MinScrapeIntervalMinutes < floor {
		t.MinScrapeIntervalMinutes = floor
	}
}

// syncManualLayer mirrors the tracker's user-entered values (typed-in stats,
// join date, recorded login) into the lowest-priority "manual" stats layer, so
// they fill gaps the API and scrape leave empty. Called after every
// create/update.
//
// For a manual-entry tracker this is also where history is recorded: a save
// that changes the numbers is the only new datapoint such a tracker ever gets.
// A save that leaves them alone (a rename, a recorded login) records nothing,
// and neither do the startup and import re-syncs, which bypass this function.
func syncManualLayer(d *Deps, t models.Tracker) {
	var before map[string]float64
	if t.Type == models.TypeManual {
		// A tracker switched to manual keeps its old API and scrape layers,
		// which outrank the typed numbers and would hide every change to them.
		clearStaleLayers(d, t.ID, manualStaleSources(d, t)...)
		if merged, err := d.Stats.Merged(t.ID); err == nil {
			before = stats.NumericSnapshot(merged)
		}
	}
	_ = d.Stats.SaveManual(t.ID, t.ManualLayer()) // empty map clears the layer
	if t.Type != models.TypeManual {
		return
	}
	if merged, err := d.Stats.Merged(t.ID); err == nil && !maps.Equal(before, stats.NumericSnapshot(merged)) {
		_ = d.Stats.RecordHistory(t.ID, merged)
	}
}

// RefuseRemovedTrackers makes the store refuse a removed tracker's data, so a
// refresh or scrape still running when it is removed can't store anything for
// it. Call it once, before anything is written.
func RefuseRemovedTrackers(d *Deps) {
	d.DB.TrackerExists = func(id string) bool { _, ok := d.Cfg.Tracker(id); return ok }
}

func deleteTracker(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		t, ok := d.Cfg.Tracker(id)
		if !ok {
			trackerWriteError(d, w, id, config.ErrTrackerNotFound)
			return
		}
		name := trackerLabel(d, t)
		// Waits for a refresh or scrape that is recording a group change or
		// deciding alerts for it, so none is decided after the removal.
		removals.Lock()
		defer removals.Unlock()
		// The tracker and its stored data go together or not at all, with
		// every write held off meanwhile, so a refresh or scrape still running
		// can't store anything for it afterwards (see store.RemoveTracker).
		// Put back, it goes at the end of the list, exactly as it was removed.
		var cfgErr error
		var taken models.Tracker
		err := d.DB.RemoveTracker(id,
			func() error { taken, cfgErr = d.Cfg.RemoveTracker(id); return cfgErr },
			func() error { return d.Cfg.AddTracker(taken) })
		if err == nil || errors.Is(err, store.ErrRemovalPending) {
			keepAlerts(d, taken)
		}
		switch {
		case errors.Is(err, store.ErrRemovalPending):
			// Removed, but its data stays until FinishRemovals deletes it.
			d.logErrorf("tracker: removed %s (%s), but its history and scrape log could not be deleted yet; Yata will retry: %v", name, id, err)
			jsonOK(w, map[string]bool{"ok": true, "history_pending": true})
			return
		case cfgErr != nil:
			trackerWriteError(d, w, id, cfgErr) // nothing was deleted
			return
		case err != nil:
			d.logErrorf("tracker: could not remove %s (%s): its history and scrape log could not be deleted, so it was kept with them: %v", name, id, err)
			jsonError(w, "store_error", http.StatusInternalServerError)
			return
		}
		d.logInfof("tracker: removed %s (%s) — history and scrape log deleted", name, id)
		jsonOK(w, map[string]bool{"ok": true})
	}
}
