package api

import (
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

func registerConfigIO(r chi.Router, d *Deps) {
	// POST, not GET. As a GET this was reachable by cross-site navigation:
	// safe methods skip the cross-site check and a SameSite=Lax cookie still
	// travels on a top-level navigation, so any page the user visited could
	// make their config.json download itself. The response is opaque to the
	// attacker, but a file full of credentials landing in Downloads on cue is
	// a workable first step for "your backup is ready, send it over".
	r.Post("/config/export", exportConfig(d))
	r.Post("/config/import", importConfig(d))
	r.Get("/backups", listBackups(d))
	r.Post("/backups", createBackup(d))
	r.Get("/history/export.csv", exportHistoryCSV(d))
}

// exportConfig sends config.json as a download. It is a BACKUP, and the only
// artifact Yata produces that is never safe to share: every tracker API key
// and session cookie is in it verbatim.
//
// The password is re-checked even though the caller already holds a session,
// because the two protect against different things. A session is enough for
// someone at a borrowed or unlocked machine; the password is not. This is the
// same bar disabling 2FA and changing the password already meet.
//
// It does not, and cannot, protect a user who has been talked into exporting
// deliberately — that is what the warning on the button is for.
func exportConfig(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Read rather than ServeFile: this is a POST, and ServeFile's
		// conditional/range handling assumes a GET. The config is small and
		// saveLocked writes it by atomic rename, so a concurrent save yields
		// either the whole old file or the whole new one, never a torn read.
		// Read, and a failure reported, before the check, so a failed read
		// spends no recovery code. The error tells a caller nothing secret.
		data, err := os.ReadFile(d.Cfg.Path())
		if err != nil {
			jsonError(w, "read_error", http.StatusInternalServerError)
			return
		}
		if !reauthenticate(d, w, r, "config export") {
			return
		}
		d.logInfof("config: exported (%d bytes) — the file contains every stored credential", len(data))
		w.Header().Set("Content-Disposition", `attachment; filename="yata-config.json"`)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
	}
}

// replaceConfig imports a config and settles the alerts of the trackers it
// leaves out. As when one tracker is removed, no alert is recorded meanwhile.
// An opted-out tracker it leaves out loses its stored data too, as Delete
// would: kept, it would show again under another address if a later import
// brought the id back there.
func replaceConfig(d *Deps, data []byte) error {
	removals.Lock()
	defer removals.Unlock()
	before, settings := d.Cfg.Trackers(), d.Cfg.Settings()
	if err := d.Cfg.Import(data, keepOptedOutAway(d)); err != nil {
		return err
	}
	settleTorrentStats(d, settings, d.Cfg.Settings())
	for _, t := range before {
		if _, kept := d.Cfg.Tracker(t.ID); kept {
			continue
		}
		keepAlerts(d, t)
		if optedOut(d, t) {
			if err := d.DB.RemoveTracker(t.ID, func() error { return nil }, nil); err != nil {
				d.logErrorf("config: the import left out the opted-out tracker %s, but its stored data could not be deleted: %v", t.ID, err)
			}
		}
	}
	return nil
}

// keepOptedOutAway refuses an import that keeps an opted-out tracker's id at
// another tracker's address: its stored stats would be shown there, now or once
// that address leaves the opt-out list. The tracker form refuses any change to
// it. Its own opt-out host written another way (www., the other scheme) is no
// move, so a backup still restores. The refusal names the entry read here:
// looked up again, a definitions reload in between could lose it.
func keepOptedOutAway(d *Deps) func(current, incoming []models.Tracker) error {
	return func(current, incoming []models.Tracker) error {
		gone := map[string]defs.OptOutEntry{}
		for _, t := range current {
			if entry, opted := d.Reg.OptOut(t.URL); opted {
				gone[t.ID] = entry
			}
		}
		for _, t := range incoming {
			was, ok := gone[t.ID]
			if !ok {
				continue
			}
			if entry, opted := d.Reg.OptOut(t.URL); !opted || entry.Host != was.Host {
				return optedOutError{was}
			}
		}
		return nil
	}
}

// importConfig replaces the entire config with the uploaded JSON (the current
// config is backed up first by the manager). Server host/port changes take
// effect on the next restart.
func importConfig(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(io.LimitReader(r.Body, 8<<20)) // 8 MB cap
		if err != nil {
			jsonError(w, "read_error", http.StatusBadRequest)
			return
		}
		if err := replaceConfig(d, data); err != nil {
			d.logWarnf("config: import rejected — %v", err)
			var opted optedOutError
			if errors.As(err, &opted) {
				jsonStatus(w, http.StatusForbidden, map[string]any{"error": opted.Error(), "opt_out": opted.entry})
				return
			}
			jsonError(w, err.Error(), http.StatusBadRequest)
			return
		}
		MoveTrackers(d)
		// Re-sync derived state from the new config (the manual stats layer:
		// typed-in stats, join dates and recorded logins).
		for _, t := range d.Cfg.Trackers() {
			_ = d.Stats.SaveManual(t.ID, t.ManualLayer())
		}
		d.logInfof("config: imported (%d trackers) — previous config backed up", len(d.Cfg.Trackers()))
		jsonOK(w, map[string]any{"ok": true})
	}
}

func listBackups(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		list, err := d.Cfg.ListBackups()
		if err != nil {
			jsonError(w, "list_error", http.StatusInternalServerError)
			return
		}
		jsonOK(w, map[string]any{"backups": list, "dir": d.Cfg.BackupDir()})
	}
}

// createBackup makes an on-demand backup and prunes to the configured limit.
func createBackup(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		path, err := d.Cfg.Backup()
		if err != nil {
			jsonError(w, "backup_error", http.StatusInternalServerError)
			return
		}
		_ = d.Cfg.PruneBackups(d.Cfg.Settings().BackupKeep)
		d.logInfof("config: manual backup created (%s)", path)
		jsonOK(w, map[string]any{"ok": true})
	}
}

// csvFieldOrder is the preferred column order for the history export; any extra
// fields are appended alphabetically.
var csvFieldOrder = []string{
	"uploaded", "downloaded", "buffer", "ratio", "seed_size",
	"seeding", "leeching", "bonus_points", "avg_seed_time", "hit_and_runs",
}

// exportHistoryCSV writes the daily-rollup history for all shown trackers as a
// wide CSV (one row per tracker per day, one column per stat) for personal analysis.
func exportHistoryCSV(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		points, err := d.DB.AllDailySince(time.Now().AddDate(0, 0, -400))
		if err != nil {
			jsonError(w, "history_error", http.StatusInternalServerError)
			return
		}
		// tracker id → display name
		names := map[string]string{}
		for _, t := range shownTrackers(d) {
			names[t.ID] = trackerLabel(d, t)
		}
		points = slices.DeleteFunc(points, func(p store.HistoryPoint) bool {
			_, shown := names[p.TrackerID]
			return !shown
		})

		// (tracker, day) → field → value; collect the set of fields seen.
		type key struct {
			id  string
			day int64
		}
		rowMap := map[key]map[string]float64{}
		fieldsSeen := map[string]bool{}
		for _, p := range points {
			k := key{p.TrackerID, p.RecordedAt}
			if rowMap[k] == nil {
				rowMap[k] = map[string]float64{}
			}
			rowMap[k][p.Field] = p.Value
			fieldsSeen[p.Field] = true
		}

		// Ordered field columns: preferred order first, then any extras.
		fields := []string{}
		for _, f := range csvFieldOrder {
			if fieldsSeen[f] {
				fields = append(fields, f)
				delete(fieldsSeen, f)
			}
		}
		extra := []string{}
		for f := range fieldsSeen {
			extra = append(extra, f)
		}
		sort.Strings(extra)
		fields = append(fields, extra...)

		// Stable row order: by day, then tracker name.
		keys := make([]key, 0, len(rowMap))
		for k := range rowMap {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].day != keys[j].day {
				return keys[i].day < keys[j].day
			}
			return names[keys[i].id] < names[keys[j].id]
		})

		w.Header().Set("Content-Disposition", `attachment; filename="yata-history.csv"`)
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		cw := csv.NewWriter(w)
		header := append([]string{"date", "tracker"}, fields...)
		_ = cw.Write(header)
		for _, k := range keys {
			rec := make([]string, 0, len(fields)+2)
			rec = append(rec, time.Unix(k.day, 0).UTC().Format("2006-01-02"))
			rec = append(rec, names[k.id])
			vals := rowMap[k]
			for _, f := range fields {
				if v, ok := vals[f]; ok {
					rec = append(rec, strconv.FormatFloat(v, 'f', -1, 64))
				} else {
					rec = append(rec, "")
				}
			}
			_ = cw.Write(rec)
		}
		cw.Flush()
	}
}
