package api

import "github.com/Yata-Dash/Yata-Dash/internal/models"

// optedOut reports whether a tracker's operator has asked not to be supported
// (defs/optout.json). Yata then shows nothing of it, what it stored earlier
// included, even if it was added before or by hand. Only its bare row in
// Settings → Trackers stays (see toView), so the user can see why it went and
// remove it. Its data stays on disk and in config exports.
func optedOut(d *Deps, t models.Tracker) bool {
	_, opted := d.Reg.OptOut(t.URL)
	return opted
}

// shownTrackers is every tracker Yata shows: all but the opted-out ones.
func shownTrackers(d *Deps) []models.Tracker {
	return keepTrackers(d, func(t models.Tracker) bool { return !optedOut(d, t) })
}

// shownTracker is the tracker with this id, unless it has opted out.
func shownTracker(d *Deps, id string) (models.Tracker, bool) {
	t, ok := d.Cfg.Tracker(id)
	if !ok || optedOut(d, t) {
		return models.Tracker{}, false
	}
	return t, true
}

// hiddenIDs is every opted-out tracker's id, for leaving out of stored data
// that is read by id.
func hiddenIDs(d *Deps) []string {
	var out []string
	for _, t := range d.Cfg.Trackers() {
		if optedOut(d, t) {
			out = append(out, t.ID)
		}
	}
	return out
}

// forgetAlerts deletes an opted-out tracker's alerts once it is gone from the
// config. Any other tracker's outlive it, but these name one Yata must not
// show, and with its address gone nothing would hide them.
func forgetAlerts(d *Deps, trackerID string) {
	if err := d.DB.DeleteAlertsOf(trackerID); err != nil {
		d.logErrorf("alerts: could not delete those of the opted-out tracker %s: %v", trackerID, err)
	}
}

// inUse reports whether a tracker counts: it is enabled, and has neither shut
// down nor opted out. One that has shut down counts as disabled, so it is in
// no total, pathway or digest and no alert rule checks it.
func inUse(d *Deps, t models.Tracker) bool {
	_, retired := d.Reg.Retired(t.URL)
	return t.Enabled && !retired && !optedOut(d, t)
}

// trackersInUse is every tracker that counts (see inUse).
func trackersInUse(d *Deps) []models.Tracker {
	return keepTrackers(d, func(t models.Tracker) bool { return inUse(d, t) })
}

func keepTrackers(d *Deps, keep func(models.Tracker) bool) []models.Tracker {
	var out []models.Tracker
	for _, t := range d.Cfg.Trackers() {
		if keep(t) {
			out = append(out, t)
		}
	}
	return out
}
