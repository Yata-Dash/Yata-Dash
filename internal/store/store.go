// Package store owns the SQLite database: stat layers (the unified stats
// engine's persistence), numeric history for sparklines, and the scrape log
// used for persistent rate limiting.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Yata-Dash/Yata-Dash/internal/fsperm"
)

// DB wraps the SQLite handle.
type DB struct {
	sql *sql.DB

	// TrackerExists reports whether a tracker is still configured. A write of
	// a tracker's data is refused once it is not (ErrTrackerGone), so a
	// refresh or scrape still running when the tracker is removed can't store
	// what it brings back. Nil accepts every tracker: tools and tests that
	// store data with no config. Set it before the first write.
	TrackerExists func(trackerID string) bool

	// life orders those writes against RemoveTracker: a write holds it shared
	// from its TrackerExists check to its commit, a removal exclusively.
	life sync.RWMutex

	// Scrape attempts RecordScrape couldn't write, per tracker, kept until a
	// later write of the log succeeds (see RecordScrape).
	scrapeMu  sync.Mutex
	unwritten map[string][]scrapeAttempt

	// Last outcomes RecordCheck couldn't write, by tracker then channel, kept
	// until a later write for that channel succeeds (see RecordCheck).
	checkMu         sync.Mutex
	unwrittenChecks map[string]map[string]Check
}

// ErrTrackerGone is returned by a write of a removed tracker's data.
var ErrTrackerGone = errors.New("the tracker has been removed")

// writing holds off RemoveTracker for one write of a tracker's data, and
// refuses a tracker that is gone. The caller calls done once it has written.
func (d *DB) writing(trackerID string) (done func(), err error) {
	d.life.RLock()
	if d.TrackerExists != nil && !d.TrackerExists(trackerID) {
		d.life.RUnlock()
		return nil, ErrTrackerGone
	}
	return d.life.RUnlock, nil
}

// Open opens (creating if needed) the database at path and migrates the schema.
func Open(path string) (*DB, error) {
	// synchronous stays FULL deliberately: under NORMAL a power cut could roll
	// back a password change or token revocation, reviving a revoked credential.
	h, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	// modernc/sqlite is happiest with a single writer connection.
	h.SetMaxOpenConns(1)
	db := &DB{sql: h}
	if err := db.migrate(); err != nil {
		h.Close()
		return nil, err
	}
	// Hardened AFTER migrate, not before: the driver creates the database on
	// first use and the WAL/SHM sidecars on the first write, so migrating is
	// what brings all three into existence. They hold live bearer session
	// tokens and the TOTP secret, and the driver creates them 0644.
	_ = Harden(path)
	return db, nil
}

// Harden tightens the database and its WAL/SHM sidecars to owner-only.
// Exported so startup can re-run it on a database created by an earlier
// version; see package fsperm for why failure is not fatal.
func Harden(path string) error {
	return fsperm.Files(path, path+"-wal", path+"-shm")
}

// Close closes the database.
func (d *DB) Close() error { return d.sql.Close() }

func (d *DB) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS stat_layers (
			tracker_id TEXT NOT NULL,
			source     TEXT NOT NULL,             -- 'api' | 'scrape'
			field      TEXT NOT NULL,             -- canonical field name
			value      TEXT NOT NULL,             -- JSON-encoded value
			updated_at INTEGER NOT NULL,          -- unix seconds
			PRIMARY KEY (tracker_id, source, field)
		)`,
		`CREATE TABLE IF NOT EXISTS history (
			tracker_id  TEXT NOT NULL,
			recorded_at INTEGER NOT NULL,         -- unix seconds
			field       TEXT NOT NULL,            -- canonical numeric field
			value       REAL NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_history_tracker ON history (tracker_id, field, recorded_at)`,
		`CREATE INDEX IF NOT EXISTS idx_history_time ON history (recorded_at)`,
		// One value per tracker/field/UTC-day (the day's latest). Drives the
		// stable long-term growth rate used for trend projections — a single
		// slow day can't skew it, and it survives restarts so projections are
		// available from setup. Tiny: ~1 row/field/day.
		//
		// recorded_at is the value's real sample time; rate maths uses it, not
		// the `day` label (see DailySamplesSince).
		`CREATE TABLE IF NOT EXISTS history_daily (
			tracker_id  TEXT NOT NULL,
			day         INTEGER NOT NULL,         -- unix seconds at UTC midnight
			field       TEXT NOT NULL,
			value       REAL NOT NULL,
			recorded_at INTEGER NOT NULL DEFAULT 0, -- unix seconds of the value's sample
			PRIMARY KEY (tracker_id, day, field)
		)`,
		// The primary key leads with tracker_id, so all-trackers day-range
		// queries need this to avoid a full scan.
		`CREATE INDEX IF NOT EXISTS idx_history_daily_day ON history_daily (day)`,
		// One row per scrape ATTEMPT (success or failure) — the persistent
		// rate-limit ledger, and since the outcome columns were added, the
		// scrape-health record (failure streaks / dead-cookie detection).
		`CREATE TABLE IF NOT EXISTS scrape_log (
			tracker_id TEXT NOT NULL,
			scraped_at INTEGER NOT NULL,          -- unix seconds
			ok         INTEGER NOT NULL DEFAULT 1,
			error_kind TEXT NOT NULL DEFAULT ''   -- scrape.Error.Kind when ok=0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_scrape_log ON scrape_log (tracker_id, scraped_at)`,
		// Single-user basic auth (id is pinned to 1 — at most one account).
		// totp_secret holds the base32 shared secret. It is written at enrolment
		// START and only becomes authoritative once totp_enabled flips — a secret
		// is never trusted until the user has proved they can generate a code
		// from it, or enabling it would lock them out of their own instance.
		`CREATE TABLE IF NOT EXISTS auth (
			id             INTEGER PRIMARY KEY CHECK (id = 1),
			username       TEXT NOT NULL,
			password_hash  TEXT NOT NULL,
			created_at     INTEGER NOT NULL,
			totp_secret    TEXT NOT NULL DEFAULT '',
			totp_enabled   INTEGER NOT NULL DEFAULT 0,
			totp_last_step INTEGER NOT NULL DEFAULT 0,
			weak_password  INTEGER NOT NULL DEFAULT 0
		)`,
		// Single-use 2FA recovery codes. Only the hash is stored; the plaintext
		// is shown once at generation. Consumed codes are kept (used_at set)
		// rather than deleted so the UI can show how many remain.
		`CREATE TABLE IF NOT EXISTS recovery_codes (
			hash       TEXT PRIMARY KEY,
			created_at INTEGER NOT NULL,
			used_at    INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			token      TEXT PRIMARY KEY,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_expiry ON sessions (expires_at)`,
		// Tracker events — point-in-time annotations for the History view
		// (group promotions/demotions; extensible via `kind`). Written
		// opportunistically by the refresh path; tiny, one row per change.
		`CREATE TABLE IF NOT EXISTS tracker_events (
			tracker_id TEXT NOT NULL,
			at         INTEGER NOT NULL,         -- unix seconds
			kind       TEXT NOT NULL,            -- 'group_change' (more later)
			detail     TEXT NOT NULL             -- e.g. "Seeker→PowerPool"
		)`,
		`CREATE INDEX IF NOT EXISTS idx_events_tracker ON tracker_events (tracker_id, at)`,
		// Connection health — one row per tracker per UTC day, counting the
		// outcomes of every contact ATTEMPT (API fetch or profile scrape).
		// A rollup rather than a per-attempt log because every consumer asks
		// the same question ("what fraction of contacts succeeded that day?"):
		// the uptime strip, the Health card's sparkline, and the timeline.
		// One row/tracker/day keeps it negligible at any retention.
		`CREATE TABLE IF NOT EXISTS connection_daily (
			tracker_id     TEXT NOT NULL,
			day            INTEGER NOT NULL,         -- unix seconds at UTC midnight
			ok_count       INTEGER NOT NULL DEFAULT 0,
			fail_count     INTEGER NOT NULL DEFAULT 0,
			last_kind      TEXT NOT NULL DEFAULT '', -- most recent failure kind that day
			-- The API channel's own tally, kept alongside the combined counts.
			-- A tracker whose API is dead but whose scrape fallback works still
			-- has successful contacts, so the combined figure alone reports it
			-- as perfectly healthy and the broken half stays invisible.
			api_ok_count   INTEGER NOT NULL DEFAULT 0,
			api_fail_count INTEGER NOT NULL DEFAULT 0,
			api_last_kind  TEXT NOT NULL DEFAULT '', -- last_kind, of the API alone
			PRIMARY KEY (tracker_id, day)
		)`,
		// Group ladders served by the tracker's OWN API (see GROUP_API_PLAN.md)
		// — one row per REVISION of a site's rules, not per fetch. A ladder
		// changes a couple of times in a week and then sits still for a year,
		// so a revision log is nearly free and turns "when did this tracker
		// change its requirements?" into a query.
		//
		// first_seen and checked_at answer different questions: without the
		// second, a ladder that correctly never changes looks ever staler and
		// gets refetched forever.
		`CREATE TABLE IF NOT EXISTS group_ladders (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			tracker_id TEXT    NOT NULL,
			first_seen INTEGER NOT NULL,          -- when this revision appeared
			checked_at INTEGER NOT NULL,          -- last confirmed still current
			hash       TEXT    NOT NULL,          -- over payload
			payload    TEXT    NOT NULL           -- the API's own JSON, per-user
			                                      -- progress stripped
		)`,
		`CREATE INDEX IF NOT EXISTS idx_group_ladders_tracker ON group_ladders (tracker_id, id DESC)`,
		// Alerts the rule engine raised, kept so the app itself is a
		// destination — without one, a user with no webhook has every alert
		// evaluated, matched and dropped (ALERTS_PANEL_PLAN.md §2).
		//
		// Rule and tracker names are denormalised on purpose: an alert records
		// something that happened, so renaming a rule or removing a tracker
		// afterwards must not rewrite history or blank the row. The ids stay so
		// the UI can still link through when the target still exists.
		`CREATE TABLE IF NOT EXISTS alerts (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			at           INTEGER NOT NULL,             -- unix seconds
			rule_id      TEXT    NOT NULL,
			rule_name    TEXT    NOT NULL,
			tracker_id   TEXT    NOT NULL DEFAULT '',  -- '' for a global signal
			tracker_name TEXT    NOT NULL DEFAULT '',
			title        TEXT    NOT NULL,
			body         TEXT    NOT NULL,
			read_at      INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_alerts_at ON alerts (at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_alerts_unread ON alerts (read_at, rule_id, tracker_id)`,
		// Clear any duplicate the old check-then-insert let through, BEFORE the
		// unique index below. A CREATE UNIQUE INDEX over existing duplicates
		// fails, and a failed migration aborts Open — so shipping the index
		// without this would refuse to start exactly the installs that hit the
		// bug it fixes.
		//
		// The oldest survives: the guard's premise is that you have not read the
		// first one yet, so the later copies are the ones saying nothing new.
		`DELETE FROM alerts WHERE read_at = 0 AND id NOT IN (
		   SELECT MIN(id) FROM alerts WHERE read_at = 0 GROUP BY rule_id, tracker_id
		 )`,
		// The "one unread alert per rule per tracker" rule, as a constraint
		// rather than a SELECT the writer hopes nothing races. AddAlert still
		// checks first so the common case does no wasted insert; this is what
		// makes it true.
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_alerts_unread_one
		   ON alerts (rule_id, tracker_id) WHERE read_at = 0`,
		// What each torrent client held when it was last read, as JSON: see
		// clientMemory in the api package.
		`CREATE TABLE IF NOT EXISTS client_memory (
			id   TEXT PRIMARY KEY,
			seen TEXT NOT NULL
		)`,
		// Integration tokens (Settings → Integrations → API access).
		// Only the SHA-256 hash is stored; the plaintext token is shown once.
		`CREATE TABLE IF NOT EXISTS api_tokens (
			id           TEXT PRIMARY KEY,
			name         TEXT NOT NULL,
			prefix       TEXT NOT NULL,             -- display hint (yata_xxxx…)
			hash         TEXT NOT NULL UNIQUE,      -- sha256 hex of the token
			created_at   INTEGER NOT NULL,
			last_used_at INTEGER NOT NULL DEFAULT 0
		)`,
		// Last outcome per contact channel (checks.go) — the Trackers table's
		// status column. A snapshot, replaced on every attempt.
		// Removals that may have stopped half-way, the tracker gone and its
		// data still here (see RemoveTracker); FinishRemovals completes them.
		`CREATE TABLE IF NOT EXISTS removed_trackers (
			tracker_id TEXT PRIMARY KEY,
			at         INTEGER NOT NULL  -- unix seconds
		)`,
		`CREATE TABLE IF NOT EXISTS tracker_checks (
			tracker_id TEXT NOT NULL,
			channel    TEXT NOT NULL,             -- api | scrape
			at         INTEGER NOT NULL,          -- unix seconds
			status     TEXT NOT NULL,             -- ok | fail | not_configured | not_applicable
			detail     TEXT NOT NULL DEFAULT '',
			fields     INTEGER NOT NULL DEFAULT 0,
			source     TEXT NOT NULL DEFAULT '',  -- test | refresh
			PRIMARY KEY (tracker_id, channel)
		)`,
		// 'version' is the Yata version that last ran on this database (see
		// LastVersion).
		`CREATE TABLE IF NOT EXISTS app_info (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
	}
	for _, s := range stmts {
		if _, err := d.sql.Exec(s); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	// Column additions to pre-existing tables (CREATE IF NOT EXISTS skips them
	// on old databases). Pre-migration scrape_log rows default to ok=1: they
	// were rate-ledger entries whose outcome was never recorded.
	if err := d.addColumns("scrape_log", map[string]string{
		"ok":         "INTEGER NOT NULL DEFAULT 1",
		"error_kind": "TEXT NOT NULL DEFAULT ''",
	}); err != nil {
		return err
	}
	// Per-channel counts arrived after connection_daily shipped in a dev build.
	// Pre-migration rows default to 0/0, which reads as "no API attempts
	// recorded that day" — the same as a scrape-only tracker, so the degraded
	// check simply stays quiet for them rather than guessing.
	if err := d.addColumns("connection_daily", map[string]string{
		"api_ok_count":   "INTEGER NOT NULL DEFAULT 0",
		"api_fail_count": "INTEGER NOT NULL DEFAULT 0",
		"api_last_kind":  "TEXT NOT NULL DEFAULT ''",
	}); err != nil {
		return err
	}
	// 2FA + the password-policy grandfathering flag arrived after auth shipped.
	// weak_password defaults to 0 ("not known to be weak"): an existing account's
	// password length can't be recovered from its bcrypt hash, so the flag is
	// only set once the user next logs in and the plaintext is briefly in hand.
	if err := d.addColumns("auth", map[string]string{
		"totp_secret":    "TEXT NOT NULL DEFAULT ''",
		"totp_enabled":   "INTEGER NOT NULL DEFAULT 0",
		"totp_last_step": "INTEGER NOT NULL DEFAULT 0",
		"weak_password":  "INTEGER NOT NULL DEFAULT 0",
	}); err != nil {
		return err
	}
	// Backfill history_daily.recorded_at: the day's newest fine point is its
	// sample time; if pruned, use the end of the day (capped at now). Only
	// rows still at 0 are touched.
	if err := d.addColumns("history_daily", map[string]string{
		"recorded_at": "INTEGER NOT NULL DEFAULT 0",
	}); err != nil {
		return err
	}
	if _, err := d.sql.Exec(`UPDATE history_daily SET recorded_at = COALESCE(
		(SELECT MAX(h.recorded_at) FROM history h
		  WHERE h.tracker_id = history_daily.tracker_id AND h.field = history_daily.field
		    AND h.recorded_at >= history_daily.day AND h.recorded_at < history_daily.day + 86400),
		MIN(history_daily.day + 86399, CAST(strftime('%s', 'now') AS INTEGER)))
		WHERE recorded_at = 0`); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	// An alert may point somewhere — the update notice links to the release.
	// A column rather than a URL buried in the body, so the panel renders a
	// deliberate link and never has to guess at what in a body is one.
	// host is the tracker's address: once it has left the config, the one way to
	// tell its alerts are an opted-out tracker's.
	if err := d.addColumns("alerts", map[string]string{
		"url":  "TEXT NOT NULL DEFAULT ''",
		"host": "TEXT NOT NULL DEFAULT ''",
	}); err != nil {
		return err
	}
	// What each token may do. One made before this keeps what it could do then.
	if err := d.addColumns("api_tokens", map[string]string{
		"access": "TEXT NOT NULL DEFAULT 'summary,highlights,history'",
	}); err != nil {
		return err
	}
	return nil
}

// addColumns adds any of the given columns missing from table (name → type
// clause). SQLite has no ADD COLUMN IF NOT EXISTS, so existing columns are
// read from table_info first.
func (d *DB) addColumns(table string, cols map[string]string) error {
	rows, err := d.sql.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	have := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return fmt.Errorf("migrate: %w", err)
		}
		have[name] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	for name, clause := range cols {
		if have[name] {
			continue
		}
		if _, err := d.sql.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, name, clause)); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	return nil
}

// ─────────────────────────────────────────────────────────────────────────────
// Stat layers
// ─────────────────────────────────────────────────────────────────────────────

// FieldValue is one stored field within a layer.
type FieldValue struct {
	Value     any
	UpdatedAt int64
}

// ReplaceLayer atomically replaces an entire source layer for a tracker.
// A fetch/scrape always produces a full snapshot of what that source knows,
// so stale fields from previous runs must not linger.
func (d *DB) ReplaceLayer(trackerID, source string, fields map[string]any, at time.Time) error {
	return d.replaceLayer(trackerID, source, fields, at, false)
}

// ReplaceLayerIfChanged is ReplaceLayer for a layer whose time should say when
// its values last changed: one already holding exactly these fields is left as
// it is.
func (d *DB) ReplaceLayerIfChanged(trackerID, source string, fields map[string]any, at time.Time) error {
	return d.replaceLayer(trackerID, source, fields, at, true)
}

func (d *DB) replaceLayer(trackerID, source string, fields map[string]any, at time.Time, onlyIfChanged bool) error {
	done, err := d.writing(trackerID)
	if err != nil {
		return err
	}
	defer done()
	enc := make(map[string]string, len(fields))
	for field, val := range fields {
		b, err := json.Marshal(val)
		if err != nil {
			continue // unserialisable value — skip rather than fail the layer
		}
		enc[field] = string(b)
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if onlyIfChanged {
		stored, err := layerValues(tx, trackerID, source)
		if err != nil {
			return err
		}
		if maps.Equal(stored, enc) {
			return nil
		}
	}
	if _, err := tx.Exec(`DELETE FROM stat_layers WHERE tracker_id = ? AND source = ?`, trackerID, source); err != nil {
		return err
	}
	ins, err := tx.Prepare(`INSERT INTO stat_layers (tracker_id, source, field, value, updated_at) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer ins.Close()
	ts := at.Unix()
	for field, val := range enc {
		if _, err := ins.Exec(trackerID, source, field, val, ts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// layerValues reads a layer's fields as stored, still JSON-encoded.
func layerValues(tx *sql.Tx, trackerID, source string) (map[string]string, error) {
	rows, err := tx.Query(`SELECT field, value FROM stat_layers WHERE tracker_id = ? AND source = ?`, trackerID, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var field, val string
		if err := rows.Scan(&field, &val); err != nil {
			return nil, err
		}
		out[field] = val
	}
	return out, rows.Err()
}

// Layer returns one source layer for a tracker.
func (d *DB) Layer(trackerID, source string) (map[string]FieldValue, error) {
	rows, err := d.sql.Query(
		`SELECT field, value, updated_at FROM stat_layers WHERE tracker_id = ? AND source = ?`,
		trackerID, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]FieldValue{}
	for rows.Next() {
		var field, raw string
		var ts int64
		if err := rows.Scan(&field, &raw, &ts); err != nil {
			return nil, err
		}
		var val any
		if err := json.Unmarshal([]byte(raw), &val); err != nil {
			continue
		}
		out[field] = FieldValue{Value: val, UpdatedAt: ts}
	}
	return out, rows.Err()
}

// LayerUpdatedAt returns when a source layer was last written (unix seconds),
// or 0 if that source has never produced data for this tracker.
//
// A layer is only written on SUCCESS — a failed fetch leaves the previous one
// untouched — so this is "when did this source last actually work", which is a
// different question from "when did we last try". The API layer's answer is
// what the dashboard's Last API Update column shows: a tracker whose API has
// been failing for a week is still being attempted every few minutes, and
// reporting the attempt would say the stats are current when they are a week
// old.
func (d *DB) LayerUpdatedAt(trackerID, source string) (int64, error) {
	var ts sql.NullInt64
	err := d.sql.QueryRow(
		`SELECT MAX(updated_at) FROM stat_layers WHERE tracker_id = ? AND source = ?`,
		trackerID, source).Scan(&ts)
	if err != nil {
		return 0, err
	}
	return ts.Int64, nil
}

// Layers returns both layers for a tracker keyed by source.
func (d *DB) Layers(trackerID string) (map[string]map[string]FieldValue, error) {
	rows, err := d.sql.Query(
		`SELECT source, field, value, updated_at FROM stat_layers WHERE tracker_id = ?`, trackerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]FieldValue{}
	for rows.Next() {
		var source, field, raw string
		var ts int64
		if err := rows.Scan(&source, &field, &raw, &ts); err != nil {
			return nil, err
		}
		var val any
		if err := json.Unmarshal([]byte(raw), &val); err != nil {
			continue
		}
		if out[source] == nil {
			out[source] = map[string]FieldValue{}
		}
		out[source][field] = FieldValue{Value: val, UpdatedAt: ts}
	}
	return out, rows.Err()
}

// WipeData clears all per-tracker data (stat layers, history, scrape log). Used
// by the login-reset recovery flow. Auth + sessions are cleared separately.
func (d *DB) WipeData() error {
	for _, q := range []string{
		`DELETE FROM stat_layers`,
		`DELETE FROM history`,
		`DELETE FROM history_daily`,
		`DELETE FROM scrape_log`,
		`DELETE FROM tracker_events`,
		`DELETE FROM connection_daily`,
		`DELETE FROM tracker_checks`,
		`DELETE FROM api_tokens`, // a recovery reset revokes integrations too
	} {
		if _, err := d.sql.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

// RemoveTracker removes a tracker and everything stored for it, all or
// nothing. Writes of any tracker's data wait while it runs, and once the
// tracker is gone from the config TrackerExists refuses them, so nothing a
// refresh or scrape was still doing can bring the data back.
//
// The data is deleted in a transaction that commits only after removeConfig
// has taken the tracker out of the config. If either fails, nothing has
// changed: the tracker is still there with all its history, and removing it
// can simply be tried again. If the commit itself fails (a full disk shows
// there), restoreConfig puts the tracker back, for the same outcome.
//
// A power cut can't split it either, as long as removeConfig's change is on
// disk when it returns: the data goes only after the tracker has, and the note
// in removed_trackers lets the next start finish what was cut off between.
//
// Only if that fails too is the tracker gone with its data still here. The
// error then wraps ErrRemovalPending, and FinishRemovals deletes the data
// later: the removal was noted in removed_trackers before it began.
func (d *DB) RemoveTracker(trackerID string, removeConfig, restoreConfig func() error) error {
	d.life.Lock()
	defer d.life.Unlock()
	if _, err := d.sql.Exec(`INSERT OR REPLACE INTO removed_trackers (tracker_id, at) VALUES (?, ?)`,
		trackerID, time.Now().Unix()); err != nil {
		return err
	}
	err := d.deleteData(trackerID, removeConfig)
	if err == nil {
		return nil
	}
	if !errors.Is(err, errCommit) {
		// Rolled back, the tracker still configured: the note is stale.
		_, _ = d.sql.Exec(`DELETE FROM removed_trackers WHERE tracker_id = ?`, trackerID)
		return err
	}
	rerr := errors.New("no way to put it back")
	if restoreConfig != nil {
		rerr = restoreConfig()
	}
	if rerr != nil {
		return errors.Join(err, fmt.Errorf("%w: putting the tracker back: %w", ErrRemovalPending, rerr))
	}
	_, _ = d.sql.Exec(`DELETE FROM removed_trackers WHERE tracker_id = ?`, trackerID)
	return err
}

// ErrRemovalPending is part of RemoveTracker's error when the tracker is gone
// but its data could not be deleted yet; FinishRemovals will.
var ErrRemovalPending = errors.New("the tracker is removed, but its data is not deleted yet")

// FinishRemovals completes removals that stopped half-way: a tracker that is
// no longer configured has its data deleted, and one that was put back keeps
// it. It does nothing until TrackerExists is set.
func (d *DB) FinishRemovals() error {
	if d.TrackerExists == nil {
		return nil
	}
	d.life.Lock()
	defer d.life.Unlock()
	rows, err := d.sql.Query(`SELECT tracker_id FROM removed_trackers`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		if d.TrackerExists(id) {
			_, err = d.sql.Exec(`DELETE FROM removed_trackers WHERE tracker_id = ?`, id)
		} else {
			err = d.deleteData(id, nil)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// DeleteTracker removes all stored data for a tracker (layers, history, log)
// in one transaction: if any of it can't be deleted, none of it is.
func (d *DB) DeleteTracker(trackerID string) error {
	d.life.Lock()
	defer d.life.Unlock()
	return d.deleteData(trackerID, nil)
}

// commit is (*sql.Tx).Commit, replaced by tests to fail a removal's commit.
var commit = (*sql.Tx).Commit

// errCommit marks deleteData's error as the commit's, after then (if given)
// had already run.
var errCommit = errors.New("commit failed")

// deleteData deletes a tracker's data, and its removal note, in one
// transaction. then, if given, runs before the commit, and its error rolls
// everything back. The caller holds life exclusively.
func (d *DB) deleteData(trackerID string, then func() error) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM stat_layers WHERE tracker_id = ?`,
		`DELETE FROM history WHERE tracker_id = ?`,
		`DELETE FROM history_daily WHERE tracker_id = ?`,
		`DELETE FROM scrape_log WHERE tracker_id = ?`,
		`DELETE FROM tracker_events WHERE tracker_id = ?`,
		`DELETE FROM connection_daily WHERE tracker_id = ?`,
		`DELETE FROM tracker_checks WHERE tracker_id = ?`,
		`DELETE FROM group_ladders WHERE tracker_id = ?`,
		`DELETE FROM removed_trackers WHERE tracker_id = ?`,
	} {
		if _, err := tx.Exec(q, trackerID); err != nil {
			return err
		}
	}
	if then != nil {
		if err := then(); err != nil {
			return err
		}
	}
	if err := commit(tx); err != nil {
		return fmt.Errorf("%w: %w", errCommit, err)
	}
	// What is still waiting to be written belongs to the deleted tracker.
	d.scrapeMu.Lock()
	delete(d.unwritten, trackerID)
	d.scrapeMu.Unlock()
	d.checkMu.Lock()
	delete(d.unwrittenChecks, trackerID)
	d.checkMu.Unlock()
	return nil
}

// ─────────────────────────────────────────────────────────────────────────────
// History (sparklines)
// ─────────────────────────────────────────────────────────────────────────────

// HistoryPoint is one recorded numeric value.
type HistoryPoint struct {
	TrackerID  string  `json:"tracker_id"`
	RecordedAt int64   `json:"recorded_at"`
	Field      string  `json:"field"`
	Value      float64 `json:"value"`
}

// AddHistory records numeric fields for a tracker at time at.
func (d *DB) AddHistory(trackerID string, at time.Time, fields map[string]float64) error {
	if len(fields) == 0 {
		return nil
	}
	done, err := d.writing(trackerID)
	if err != nil {
		return err
	}
	defer done()
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ins, err := tx.Prepare(`INSERT INTO history (tracker_id, recorded_at, field, value) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer ins.Close()
	ts := at.Unix()
	for f, v := range fields {
		if _, err := ins.Exec(trackerID, ts, f, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LatestHistoryAt returns when a tracker's newest history point was recorded
// (unix seconds; 0 = none).
func (d *DB) LatestHistoryAt(trackerID string) (int64, error) {
	var ts sql.NullInt64
	err := d.sql.QueryRow(`SELECT MAX(recorded_at) FROM history WHERE tracker_id = ?`, trackerID).Scan(&ts)
	return ts.Int64, err
}

// PruneHistory deletes points older than before.
func (d *DB) PruneHistory(before time.Time) error {
	_, err := d.sql.Exec(`DELETE FROM history WHERE recorded_at < ?`, before.Unix())
	return err
}

// TrackerHistorySince returns one tracker's fine-grained points since `since`,
// oldest first (the weekly digest's deltas).
func (d *DB) TrackerHistorySince(trackerID string, since time.Time) ([]HistoryPoint, error) {
	rows, err := d.sql.Query(
		`SELECT recorded_at, field, value FROM history WHERE tracker_id = ? AND recorded_at >= ? ORDER BY recorded_at ASC`,
		trackerID, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HistoryPoint
	for rows.Next() {
		p := HistoryPoint{TrackerID: trackerID}
		if err := rows.Scan(&p.RecordedAt, &p.Field, &p.Value); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// FieldEndpointsSince returns, per field, the oldest and newest fine points
// since `since` (one point if they coincide; absent if none), using two
// index seeks per field instead of loading the whole window.
func (d *DB) FieldEndpointsSince(trackerID string, fields []string, since time.Time) (map[string][]HistoryPoint, error) {
	out := map[string][]HistoryPoint{}
	if len(fields) == 0 {
		return out, nil
	}
	// One round trip. Each arm is its own LIMIT 1 subquery so SQLite seeks to
	// the end of the index range rather than scanning it.
	const arm = `SELECT * FROM (SELECT field, recorded_at, value FROM history
		WHERE tracker_id = ? AND field = ? AND recorded_at >= ? ORDER BY recorded_at %s LIMIT 1)`
	parts := make([]string, 0, 2*len(fields))
	args := make([]any, 0, 6*len(fields))
	for _, f := range fields {
		parts = append(parts, fmt.Sprintf(arm, "ASC"), fmt.Sprintf(arm, "DESC"))
		args = append(args, trackerID, f, since.Unix(), trackerID, f, since.Unix())
	}
	rows, err := d.sql.Query(strings.Join(parts, " UNION ALL "), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// UNION ALL keeps arm order, so each field's oldest row precedes its newest.
	for rows.Next() {
		p := HistoryPoint{TrackerID: trackerID}
		if err := rows.Scan(&p.Field, &p.RecordedAt, &p.Value); err != nil {
			return nil, err
		}
		if pts := out[p.Field]; len(pts) == 1 && pts[0].RecordedAt == p.RecordedAt {
			continue
		}
		out[p.Field] = append(out[p.Field], p)
	}
	return out, rows.Err()
}

// DailyRiseSince adds up how far one field rose from day to day since
// `since`, counting from the last daily value before it. Falls are ignored, so
// a count that went 2 → 1 → 2 rose by one. A first value with none before it
// is not a rise: a tracker added today has not just gained its whole count.
func (d *DB) DailyRiseSince(trackerID, field string, since time.Time) (float64, error) {
	day := utcDay(since)
	rows, err := d.sql.Query(`SELECT day, value FROM (SELECT day, value FROM history_daily
			WHERE tracker_id = ? AND field = ? AND day < ? ORDER BY day DESC LIMIT 1)
		UNION ALL
		SELECT day, value FROM history_daily WHERE tracker_id = ? AND field = ? AND day >= ?`,
		trackerID, field, day, trackerID, field, day)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type point struct {
		day   int64
		value float64
	}
	var pts []point
	for rows.Next() {
		var p point
		if err := rows.Scan(&p.day, &p.value); err != nil {
			return 0, err
		}
		pts = append(pts, p)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i].day < pts[j].day })
	rise := 0.0
	for i := 1; i < len(pts); i++ {
		if step := pts[i].value - pts[i-1].value; step > 0 {
			rise += step
		}
	}
	return rise, nil
}

// ─────────────────────────────────────────────────────────────────────────────
// Daily rollups (stable long-term trends)
// ─────────────────────────────────────────────────────────────────────────────

func utcDay(at time.Time) int64 {
	u := at.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC).Unix()
}

// RecordDaily upserts the latest value of each field for the UTC day of `at`.
// The last write of the day wins, so each day ends with that day's final value.
func (d *DB) RecordDaily(trackerID string, at time.Time, fields map[string]float64) error {
	if len(fields) == 0 {
		return nil
	}
	day := utcDay(at)
	done, err := d.writing(trackerID)
	if err != nil {
		return err
	}
	defer done()
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	up, err := tx.Prepare(`INSERT INTO history_daily (tracker_id, day, field, value, recorded_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(tracker_id, day, field) DO UPDATE SET value = excluded.value, recorded_at = excluded.recorded_at`)
	if err != nil {
		return err
	}
	defer up.Close()
	ts := at.Unix()
	for f, v := range fields {
		if _, err := up.Exec(trackerID, day, f, v, ts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DailySince returns one tracker's daily rollup points since `since`, oldest
// first. RecordedAt carries the day's UTC-midnight timestamp.
func (d *DB) DailySince(trackerID string, since time.Time) ([]HistoryPoint, error) {
	rows, err := d.sql.Query(
		`SELECT day, field, value FROM history_daily WHERE tracker_id = ? AND day >= ? ORDER BY day ASC`,
		trackerID, utcDay(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HistoryPoint
	for rows.Next() {
		p := HistoryPoint{TrackerID: trackerID}
		if err := rows.Scan(&p.RecordedAt, &p.Field, &p.Value); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DailySamplesSince is DailySince with RecordedAt set to each value's real
// sample time, not the midnight label, which can be off by up to a day.
func (d *DB) DailySamplesSince(trackerID string, since time.Time) ([]HistoryPoint, error) {
	rows, err := d.sql.Query(
		`SELECT recorded_at, field, value FROM history_daily WHERE tracker_id = ? AND day >= ? ORDER BY day ASC`,
		trackerID, utcDay(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HistoryPoint
	for rows.Next() {
		p := HistoryPoint{TrackerID: trackerID}
		if err := rows.Scan(&p.RecordedAt, &p.Field, &p.Value); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// AllDailySince returns daily rollup points for ALL trackers since `since`,
// oldest first (used for the history CSV export). RecordedAt carries the day's
// UTC-midnight timestamp.
func (d *DB) AllDailySince(since time.Time) ([]HistoryPoint, error) {
	rows, err := d.sql.Query(
		`SELECT tracker_id, day, field, value FROM history_daily WHERE day >= ? ORDER BY day ASC, tracker_id ASC`,
		utcDay(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HistoryPoint
	for rows.Next() {
		var p HistoryPoint
		if err := rows.Scan(&p.TrackerID, &p.RecordedAt, &p.Field, &p.Value); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// FirstRecordedAt returns when a tracker's history begins (unix seconds), or 0
// if it has none.
func (d *DB) FirstRecordedAt(trackerID string) (int64, error) {
	var at int64
	err := d.sql.QueryRow(
		`SELECT MAX(day, recorded_at) FROM history_daily WHERE tracker_id = ? ORDER BY day LIMIT 1`,
		trackerID).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return at, err
}

// PruneDaily deletes daily rollups older than before.
func (d *DB) PruneDaily(before time.Time) error {
	_, err := d.sql.Exec(`DELETE FROM history_daily WHERE day < ?`, utcDay(before))
	return err
}

// ─────────────────────────────────────────────────────────────────────────────
// Filtered series (History view) — generalized DailySince with optional
// tracker/field filters so payloads stay bounded server-side. The unfiltered
// original above stays intact for its existing callers.
// ─────────────────────────────────────────────────────────────────────────────

// SeriesFine returns fine-grained history points at or after since, oldest
// first, filtered to the given tracker IDs and fields (empty slice = all).
func (d *DB) SeriesFine(trackerIDs, fields []string, since time.Time) ([]HistoryPoint, error) {
	q, args := seriesQuery(
		`SELECT tracker_id, recorded_at, field, value FROM history`,
		"recorded_at", trackerIDs, fields, since.Unix())
	return d.queryPoints(q, args)
}

// SeriesDaily returns daily rollup points at or after since, oldest first,
// filtered like SeriesFine. RecordedAt carries the day's UTC midnight.
func (d *DB) SeriesDaily(trackerIDs, fields []string, since time.Time) ([]HistoryPoint, error) {
	q, args := seriesQuery(
		`SELECT tracker_id, day, field, value FROM history_daily`,
		"day", trackerIDs, fields, utcDay(since))
	return d.queryPoints(q, args)
}

// seriesQuery builds the filtered WHERE clause shared by both series tables.
func seriesQuery(sel, timeCol string, trackerIDs, fields []string, sinceUnix int64) (string, []any) {
	q := sel + ` WHERE ` + timeCol + ` >= ?`
	args := []any{sinceUnix}
	if len(trackerIDs) > 0 {
		q += ` AND tracker_id IN (` + placeholders(len(trackerIDs)) + `)`
		for _, id := range trackerIDs {
			args = append(args, id)
		}
	}
	if len(fields) > 0 {
		q += ` AND field IN (` + placeholders(len(fields)) + `)`
		for _, f := range fields {
			args = append(args, f)
		}
	}
	q += ` ORDER BY ` + timeCol + ` ASC, tracker_id ASC`
	return q, args
}

func placeholders(n int) string {
	s := make([]byte, 0, n*2)
	for i := range n {
		if i > 0 {
			s = append(s, ',')
		}
		s = append(s, '?')
	}
	return string(s)
}

func (d *DB) queryPoints(q string, args []any) ([]HistoryPoint, error) {
	rows, err := d.sql.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HistoryPoint
	for rows.Next() {
		var p HistoryPoint
		if err := rows.Scan(&p.TrackerID, &p.RecordedAt, &p.Field, &p.Value); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ─────────────────────────────────────────────────────────────────────────────
// Scrape log (persistent rate limiting + scrape health)
// ─────────────────────────────────────────────────────────────────────────────

// RecordScrape logs one scrape attempt — success or failure — at time at.
// Every attempt counts toward the rate-limit ledger; the outcome feeds the
// scrape-health view (failure streaks, dead-cookie detection).
//
// An attempt that can't be written is kept, and LastScrape and ScrapesSince
// write it before they read. While that still fails they fail too, so the
// scrape policy refuses (ledger_error) rather than counting from a log that
// is missing a request the tracker received.
func (d *DB) RecordScrape(trackerID string, at time.Time, ok bool, errorKind string) error {
	if ok {
		errorKind = ""
	}
	// Refused, not kept: a removed tracker's attempts have no log to go in.
	done, err := d.writing(trackerID)
	if err != nil {
		return err
	}
	defer done()
	d.scrapeMu.Lock()
	defer d.scrapeMu.Unlock()
	if d.unwritten == nil {
		d.unwritten = map[string][]scrapeAttempt{}
	}
	d.unwritten[trackerID] = append(d.unwritten[trackerID], scrapeAttempt{at.Unix(), ok, errorKind})
	return d.writeScrapesLocked(trackerID)
}

type scrapeAttempt struct {
	at   int64
	ok   bool
	kind string
}

// writeScrapesLocked writes a tracker's unwritten scrape attempts in order and
// keeps the ones it couldn't. The caller holds scrapeMu, and life at least
// shared, so a removal can't land between its write and its bookkeeping. It
// refuses a tracker that is gone, whose log is waiting to be deleted.
func (d *DB) writeScrapesLocked(trackerID string) error {
	q := d.unwritten[trackerID]
	if len(q) > 0 && d.TrackerExists != nil && !d.TrackerExists(trackerID) {
		return ErrTrackerGone
	}
	for len(q) > 0 {
		a := q[0]
		if _, err := d.sql.Exec(
			`INSERT INTO scrape_log (tracker_id, scraped_at, ok, error_kind) VALUES (?, ?, ?, ?)`,
			trackerID, a.at, a.ok, a.kind); err != nil {
			d.unwritten[trackerID] = q
			return err
		}
		q = q[1:]
	}
	delete(d.unwritten, trackerID)
	return nil
}

// ScrapeHealth is the outcome summary of a tracker's recent scrape attempts.
type ScrapeHealth struct {
	LastOK              bool   // latest attempt succeeded (true when no attempts)
	LastKind            string // error kind of the latest attempt ("" when ok)
	LastAt              int64  // unix time of the latest attempt (0 = none)
	PrevFailKind        string // error kind of the attempt before it ("" if ok/none)
	ConsecutiveFailures int    // failures since the last success (log retention caps it)
}

// GetScrapeHealth summarises the tail of the scrape log for one tracker.
func (d *DB) GetScrapeHealth(trackerID string) (ScrapeHealth, error) {
	h := ScrapeHealth{LastOK: true}
	rows, err := d.sql.Query(
		`SELECT ok, error_kind, scraped_at FROM scrape_log
		 WHERE tracker_id = ? ORDER BY scraped_at DESC, rowid DESC LIMIT 2`, trackerID)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	for i := 0; rows.Next(); i++ {
		var ok bool
		var kind string
		var at int64
		if err := rows.Scan(&ok, &kind, &at); err != nil {
			return h, err
		}
		if i == 0 {
			h.LastOK, h.LastKind, h.LastAt = ok, kind, at
		} else if !ok {
			h.PrevFailKind = kind
		}
	}
	if err := rows.Err(); err != nil {
		return h, err
	}
	if h.LastOK {
		return h, nil // streak is 0 by definition; skip the count query
	}
	err = d.sql.QueryRow(
		`SELECT COUNT(*) FROM scrape_log WHERE tracker_id = ? AND scraped_at >
		   COALESCE((SELECT MAX(scraped_at) FROM scrape_log WHERE tracker_id = ? AND ok = 1), 0)`,
		trackerID, trackerID).Scan(&h.ConsecutiveFailures)
	return h, err
}

// LastScrape returns the unix time of the most recent scrape (0 if none).
// It fails while an attempt RecordScrape couldn't write still can't be.
func (d *DB) LastScrape(trackerID string) (int64, error) {
	d.life.RLock()
	defer d.life.RUnlock()
	d.scrapeMu.Lock()
	defer d.scrapeMu.Unlock()
	if err := d.writeScrapesLocked(trackerID); err != nil {
		return 0, err
	}
	var ts sql.NullInt64
	err := d.sql.QueryRow(`SELECT MAX(scraped_at) FROM scrape_log WHERE tracker_id = ?`, trackerID).Scan(&ts)
	if err != nil {
		return 0, err
	}
	return ts.Int64, nil
}

// ScrapesSince counts scrapes at or after since (used for the UTC daily cap).
// It fails while an attempt RecordScrape couldn't write still can't be.
func (d *DB) ScrapesSince(trackerID string, since time.Time) (int, error) {
	d.life.RLock()
	defer d.life.RUnlock()
	d.scrapeMu.Lock()
	defer d.scrapeMu.Unlock()
	if err := d.writeScrapesLocked(trackerID); err != nil {
		return 0, err
	}
	var n int
	err := d.sql.QueryRow(
		`SELECT COUNT(*) FROM scrape_log WHERE tracker_id = ? AND scraped_at >= ?`,
		trackerID, since.Unix()).Scan(&n)
	return n, err
}

// PruneScrapeLog deletes log entries older than before (housekeeping).
func (d *DB) PruneScrapeLog(before time.Time) error {
	_, err := d.sql.Exec(`DELETE FROM scrape_log WHERE scraped_at < ?`, before.Unix())
	return err
}
