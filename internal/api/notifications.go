package api

import (
	"encoding/json"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/notify"
)

func registerNotifications(r chi.Router, d *Deps) {
	r.Get("/notifications", getNotifications(d))
	r.Put("/notifications", putNotifications(d))
	r.Patch("/notifications", patchNotifications(d))
	r.Post("/notifications/test", testNotification(d))
	r.Post("/notifications/dryrun", dryRunNotification(d))
	r.Get("/notifications/export", exportNotifications(d))
	r.Get("/notifications/digest/preview", previewDigest(d))
	r.Post("/notifications/digest/send", sendDigestNow(d))
}

// exportNotifications streams the alert config (destinations + rules) as a
// SHARE-SAFE download: destination secrets (webhook URL, token, chat id) are
// stripped so the file can be posted publicly. Names, types, and all rules
// survive. Re-importing into the SAME instance keeps working — putNotifications
// backfills secrets for matching destination IDs — and anyone else who imports
// it just re-enters their own webhooks. Full-fidelity backup = config export.
func exportNotifications(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		n := d.Cfg.Notifications()
		for i := range n.Destinations {
			n.Destinations[i].URL = ""
			n.Destinations[i].Token = ""
			n.Destinations[i].ChatID = ""
		}
		w.Header().Set("Content-Disposition", `attachment; filename="yata-alerts.json"`)
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(n)
	}
}

// getNotifications returns the configured destinations and rules. Secrets are
// returned as-is (this is behind auth and the editor needs them) — keep the
// instance protected if it's exposed.
func getNotifications(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		jsonOK(w, d.Cfg.Notifications())
	}
}

// putNotifications replaces the whole notification config (destinations + rules).
func putNotifications(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var n models.NotificationConfig
		if err := json.NewDecoder(r.Body).Decode(&n); err != nil {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		// digestDueAt has no sensible reading of an out-of-range schedule.
		if n.Digest.Weekday < 0 || n.Digest.Weekday > 6 {
			jsonError(w, "digest weekday must be 0 (Sunday) to 6 (Saturday)", http.StatusBadRequest)
			return
		}
		if n.Digest.Hour < 0 || n.Digest.Hour > 23 {
			jsonError(w, "digest hour must be 0 to 23", http.StatusBadRequest)
			return
		}
		// The editor round-trips only destinations and rules, so a decode
		// leaves the batch counter at 0, which means "no batch has run": every
		// seeded rule the user has deleted would come back on the next restart.
		existing := d.Cfg.Notifications()
		n.SeedVersion = existing.SeedVersion
		// Digest send history is NOT copied from `existing`: that read can be
		// stale. UpdateNotifications carries it forward under its own lock.
		// Backfill secrets for known destinations arriving with none — this is
		// how re-importing a share-safe export (URL/token/chat id stripped) into
		// the same instance keeps its webhooks working.
		existingDests := map[string]models.NotifyDestination{}
		for _, dst := range existing.Destinations {
			existingDests[dst.ID] = dst
		}
		for i := range n.Destinations {
			if old, ok := existingDests[n.Destinations[i].ID]; ok {
				backfillSecrets(&n.Destinations[i], old)
			}
		}
		// Assign IDs to any new destinations/rules.
		for i := range n.Destinations {
			if n.Destinations[i].ID == "" {
				n.Destinations[i].ID = newToken()[:16]
			}
		}
		for i := range n.Rules {
			if n.Rules[i].ID == "" {
				n.Rules[i].ID = newToken()[:16]
			}
		}
		// Identify newly-created rules (ids not present before this save) so we
		// can announce any that already meet their conditions.
		oldIDs := map[string]bool{}
		for _, r := range d.Cfg.Notifications().Rules {
			oldIDs[r.ID] = true
		}

		if err := d.Cfg.UpdateNotifications(n); err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		d.logInfof("notifications: saved (%d destinations, %d rules)", len(n.Destinations), len(n.Rules))

		var newRules []models.AlertRule
		for _, r := range d.Cfg.Notifications().Rules {
			if !oldIDs[r.ID] {
				newRules = append(newRules, r)
			}
		}
		announceRules(d, newRules)
		jsonOK(w, d.Cfg.Notifications())
	}
}

// announceRules follows a save of the rules: the engine forgets those that no
// longer apply, and the newly added ones raise the alerts they already meet. A
// tracker removed meanwhile raises none: like a refresh's recording step,
// deciding a tracker's alerts holds off its removal (see removals).
func announceRules(d *Deps, rules []models.AlertRule) {
	if d.Alerts == nil {
		return
	}
	d.Alerts.ForgetInactive()
	if len(rules) == 0 {
		return
	}
	d.Alerts.Announce(rules, labelledAll(d, trackersInUse(d)), func(id string) models.MergedStats {
		m, _ := d.Stats.Merged(id)
		return m
	}, trendFnFor(d), func(id string) (func(), bool) { return whileExists(d, id) })
}

// backfillSecrets gives a destination arriving with no URL, token or chat id
// the stored ones: a share-safe export has them stripped.
func backfillSecrets(dst *models.NotifyDestination, stored models.NotifyDestination) {
	if dst.URL == "" && dst.Token == "" && dst.ChatID == "" {
		dst.URL, dst.Token, dst.ChatID = stored.URL, stored.Token, stored.ChatID
	}
}

// notificationsPatch is the body of PATCH /api/notifications: only what one
// editor changed. Destinations and rules are whole items matched by id (a new
// id adds one); anything not named is left as stored, so a tab open since
// before another tab's save can't put old rules back.
type notificationsPatch struct {
	UpsertDestinations []models.NotifyDestination `json:"upsert_destinations"`
	DeleteDestinations []string                   `json:"delete_destinations"`
	UpsertRules        []models.AlertRule         `json:"upsert_rules"`
	DeleteRules        []string                   `json:"delete_rules"`
	Digest             *digestPatch               `json:"digest"`
	ClientDown         *clientDownPatch           `json:"client_down"`
}

type clientDownPatch struct {
	Enabled      *bool     `json:"enabled"`
	Destinations *[]string `json:"destinations"`
}

// digestPatch holds the digest schedule fields that changed.
type digestPatch struct {
	Enabled      *bool     `json:"enabled"`
	Weekday      *int      `json:"weekday"`
	Hour         *int      `json:"hour"`
	Destinations *[]string `json:"destinations"`
}

// apply edits n and returns the rules it added (ids not stored before).
// Deletes run first; an upsert of an id deleted elsewhere adds it back,
// since that edit is the newer one.
func (p notificationsPatch) apply(n *models.NotificationConfig) []models.AlertRule {
	drop := map[string]bool{}
	for _, id := range p.DeleteDestinations {
		drop[id] = true
	}
	kept := n.Destinations[:0]
	for _, dst := range n.Destinations {
		if !drop[dst.ID] {
			kept = append(kept, dst)
		}
	}
	n.Destinations = kept
	for _, dst := range p.UpsertDestinations {
		if dst.ID == "" {
			dst.ID = newToken()[:16]
		}
		if i := slices.IndexFunc(n.Destinations, func(x models.NotifyDestination) bool { return x.ID == dst.ID }); i >= 0 {
			backfillSecrets(&dst, n.Destinations[i])
			n.Destinations[i] = dst
		} else {
			n.Destinations = append(n.Destinations, dst)
		}
	}

	drop = map[string]bool{}
	for _, id := range p.DeleteRules {
		drop[id] = true
	}
	rules := n.Rules[:0]
	for _, r := range n.Rules {
		if !drop[r.ID] {
			rules = append(rules, r)
		}
	}
	n.Rules = rules
	var added []models.AlertRule
	for _, r := range p.UpsertRules {
		if r.ID == "" {
			r.ID = newToken()[:16]
		}
		if i := slices.IndexFunc(n.Rules, func(x models.AlertRule) bool { return x.ID == r.ID }); i >= 0 {
			n.Rules[i] = r
		} else {
			n.Rules = append(n.Rules, r)
			added = append(added, r)
		}
	}

	if g := p.Digest; g != nil {
		if g.Enabled != nil {
			n.Digest.Enabled = *g.Enabled
		}
		if g.Weekday != nil {
			n.Digest.Weekday = *g.Weekday
		}
		if g.Hour != nil {
			n.Digest.Hour = *g.Hour
		}
		if g.Destinations != nil {
			n.Digest.Destinations = append([]string{}, *g.Destinations...)
		}
	}
	if c := p.ClientDown; c != nil {
		if c.Enabled != nil {
			n.ClientDown.Enabled = c.Enabled
		}
		if c.Destinations != nil {
			n.ClientDown.Destinations = append([]string{}, *c.Destinations...)
		}
	}
	return added
}

// patchNotifications applies one editor's changes to the stored alerts.
// Import still uses PUT: replacing everything is what it means.
func patchNotifications(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var p notificationsPatch
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		if g := p.Digest; g != nil {
			if g.Weekday != nil && (*g.Weekday < 0 || *g.Weekday > 6) {
				jsonError(w, "digest weekday must be 0 (Sunday) to 6 (Saturday)", http.StatusBadRequest)
				return
			}
			if g.Hour != nil && (*g.Hour < 0 || *g.Hour > 23) {
				jsonError(w, "digest hour must be 0 to 23", http.StatusBadRequest)
				return
			}
		}
		var added []models.AlertRule
		n, err := d.Cfg.PatchNotifications(func(n *models.NotificationConfig) error {
			added = p.apply(n)
			return nil
		})
		if err != nil {
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		d.logInfof("notifications: saved changes (%d destinations, %d rules)", len(n.Destinations), len(n.Rules))
		// Same as PUT: a new rule that is already met says so now.
		announceRules(d, added)
		jsonOK(w, n)
	}
}

// dryRunNotification evaluates a rule supplied in the body (so unsaved edits
// can be tested) against every in-scope enabled tracker's current merged
// stats. Nothing is sent and engine edge-trigger state is untouched — the
// response just reports which trackers would fire right now.
func dryRunNotification(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var rule models.AlertRule
		if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		if len(rule.Conditions) == 0 {
			jsonError(w, "rule has no conditions", http.StatusBadRequest)
			return
		}
		results := notify.DryRun(rule, labelledAll(d, trackersInUse(d)), func(id string) models.MergedStats {
			m, _ := d.Stats.Merged(id)
			return m
		}, trendFnFor(d))
		jsonOK(w, map[string]any{"results": results})
	}
}

// testNotification sends a test message to a destination supplied in the body
// (so the user can test before saving).
func testNotification(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var dest models.NotifyDestination
		if err := json.NewDecoder(r.Body).Decode(&dest); err != nil {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		// Testing the notification centre writes a real row rather than posting
		// anywhere — the point of a test is to prove delivery works, and for
		// this destination delivery IS the row.
		if dest.IsInApp() {
			NewAlertRecorder(d).RecordAlert("test", "Test notification", "", "",
				"Yata test notification", "If you can read this, the notification centre is working. 🎉")
			jsonOK(w, map[string]any{"ok": true})
			return
		}
		auditPrivateDestination(d, "notification", dest.URL)
		if err := notify.Send(dest, "Yata test notification",
			"If you can read this, your destination is working. 🎉"); err != nil {
			jsonStatus(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		jsonOK(w, map[string]any{"ok": true})
	}
}
