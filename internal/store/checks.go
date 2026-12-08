package store

import "time"

// Last known outcome per contact channel — what the Trackers table's status
// column shows. One row per tracker per channel ("api" / "scrape"), replaced
// on every attempt, so it is a snapshot rather than a log: scrape_log keeps
// the attempts for rate-limit arithmetic, connection_daily the tallies for
// uptime, and this holds the one fact the column needs — what happened last
// time and when.
//
// Written by the Test button AND by ordinary refreshes, so the column no
// longer reads "Not tested" until someone presses Test: a refresh that just
// failed with an expired cookie is the same news, and it survives a restart.

// Check is one channel's last outcome. Status/Detail/Fields carry the same
// values as api.CheckResult (ok, fail, not_configured, …); Source says
// whether a Test produced it or a refresh did.
type Check struct {
	TrackerID string
	Channel   string // "api" | "scrape"
	At        int64  // unix seconds
	Status    string
	Detail    string
	Fields    int
	Source    string // "test" | "refresh"
}

// RecordCheck replaces the tracker's last outcome for that channel.
//
// An outcome that can't be written is kept, and Checks returns it until a
// later write for the same channel succeeds: otherwise a Test whose results
// couldn't be stored would vanish from the table on the next reload, which
// would go back to showing an older outcome as if nothing had happened.
func (d *DB) RecordCheck(c Check) error {
	if c.At == 0 {
		c.At = time.Now().Unix()
	}
	done, err := d.writing(c.TrackerID)
	if err != nil {
		return err
	}
	defer done()
	d.checkMu.Lock()
	defer d.checkMu.Unlock()
	_, err = d.sql.Exec(
		`INSERT INTO tracker_checks (tracker_id, channel, at, status, detail, fields, source)
		   VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(tracker_id, channel) DO UPDATE SET
		   at = excluded.at, status = excluded.status, detail = excluded.detail,
		   fields = excluded.fields, source = excluded.source`,
		c.TrackerID, c.Channel, c.At, c.Status, c.Detail, c.Fields, c.Source)
	if err != nil {
		if d.unwrittenChecks == nil {
			d.unwrittenChecks = map[string]map[string]Check{}
		}
		if d.unwrittenChecks[c.TrackerID] == nil {
			d.unwrittenChecks[c.TrackerID] = map[string]Check{}
		}
		d.unwrittenChecks[c.TrackerID][c.Channel] = c
		return err
	}
	delete(d.unwrittenChecks[c.TrackerID], c.Channel)
	if len(d.unwrittenChecks[c.TrackerID]) == 0 {
		delete(d.unwrittenChecks, c.TrackerID)
	}
	return nil
}

// Checks returns every tracker's last outcomes, keyed by tracker ID then
// channel, including any RecordCheck couldn't write. If the table can't be
// read, those are still returned, with the error.
func (d *DB) Checks() (map[string]map[string]Check, error) {
	out := map[string]map[string]Check{}
	put := func(c Check) {
		if out[c.TrackerID] == nil {
			out[c.TrackerID] = map[string]Check{}
		}
		out[c.TrackerID][c.Channel] = c
	}
	err := d.readChecks(put)
	d.checkMu.Lock()
	defer d.checkMu.Unlock()
	for _, byChannel := range d.unwrittenChecks {
		for _, c := range byChannel {
			put(c)
		}
	}
	return out, err
}

func (d *DB) readChecks(put func(Check)) error {
	rows, err := d.sql.Query(
		`SELECT tracker_id, channel, at, status, detail, fields, source FROM tracker_checks`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c Check
		if err := rows.Scan(&c.TrackerID, &c.Channel, &c.At, &c.Status, &c.Detail, &c.Fields, &c.Source); err != nil {
			return err
		}
		put(c)
	}
	return rows.Err()
}
