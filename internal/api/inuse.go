package api

import (
	"strings"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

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

// shownIDs is the id of every tracker Yata shows, for picking rows out of
// stored data. A row whose tracker has left the config isn't shown either:
// with its address gone, nothing could tell whether it has opted out.
func shownIDs(d *Deps) map[string]bool {
	out := map[string]bool{}
	for _, t := range shownTrackers(d) {
		out[t.ID] = true
	}
	return out
}

// hiddenIDs is every opted-out tracker's id, for leaving out of the alerts.
// Those of a tracker that has left the config are kept, and shown, until it
// opts out (see ForgetOptedOutAlerts).
func hiddenIDs(d *Deps) []string {
	var out []string
	for _, t := range d.Cfg.Trackers() {
		if optedOut(d, t) {
			out = append(out, t.ID)
		}
	}
	return out
}

// optedOutError refuses to add or change a tracker at an address whose operator
// has opted out. trackerWriteError answers with it.
type optedOutError struct{ entry defs.OptOutEntry }

func (optedOutError) Error() string { return "tracker_opted_out" }

// refuseOptedOut is an optedOutError if the operator at this address has opted
// out. For a change, call it inside the config's write: moved to another
// address, the tracker's stored stats would be shown under that.
func refuseOptedOut(d *Deps, url string) error {
	if entry, opted := d.Reg.OptOut(url); opted {
		return optedOutError{entry}
	}
	return nil
}

// alertHost is the address kept with a tracker's alerts.
func alertHost(t models.Tracker) string { return hostOfURL(strings.TrimSpace(t.URL)) }

// keepAlerts settles the alerts of a tracker that has just left the config.
// They outlive it, with its last address, so they can still be found if it opts
// out later. An opted-out one's are deleted: they name a tracker Yata must not show.
func keepAlerts(d *Deps, t models.Tracker) {
	if optedOut(d, t) {
		forgetAlerts(d, t.ID)
		return
	}
	setAlertsHost(d, t)
}

func setAlertsHost(d *Deps, t models.Tracker) {
	if err := d.DB.SetAlertsHost(t.ID, alertHost(t)); err != nil {
		d.logErrorf("alerts: could not keep the address of the tracker %s: %v", t.ID, err)
	}
}

// ForgetOptedOutAlerts deletes the alerts of trackers that have opted out since
// they left the config, and gives alerts raised before Yata kept a tracker's
// address theirs while it is still known. It runs whenever the opt-out list may
// have changed: at startup and when the definitions are reloaded.
func ForgetOptedOutAlerts(d *Deps) {
	origins, err := d.DB.AlertOrigins()
	if err != nil {
		d.logErrorf("alerts: could not look for those of opted-out trackers: %v", err)
		return
	}
	for _, o := range origins {
		t, kept := d.Cfg.Tracker(o.TrackerID)
		switch {
		case kept && o.Host == "":
			setAlertsHost(d, t)
		case !kept && optedOutOrigin(d, o):
			forgetAlerts(d, o.TrackerID)
		}
	}
}

// optedOutOrigin reports whether an alert came from an opted-out tracker: by
// its address, or by its name if it was removed before Yata kept that.
func optedOutOrigin(d *Deps, o store.AlertOrigin) bool {
	if o.Host != "" {
		_, opted := d.Reg.OptOut(o.Host)
		return opted
	}
	for _, e := range d.Reg.OptOuts() {
		if strings.EqualFold(o.TrackerName, e.Name) || strings.EqualFold(o.TrackerName, e.Host) {
			return true
		}
	}
	return false
}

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
