package api

import "github.com/Yata-Dash/Yata-Dash/internal/models"

// inUse reports whether a tracker counts: it is enabled, and has not shut
// down. One that has shut down counts as disabled, so it is in no total,
// pathway or digest and no alert rule checks it.
func inUse(d *Deps, t models.Tracker) bool {
	_, retired := d.Reg.Retired(t.URL)
	return t.Enabled && !retired
}

// trackersInUse is every tracker that counts (see inUse).
func trackersInUse(d *Deps) []models.Tracker {
	var out []models.Tracker
	for _, t := range d.Cfg.Trackers() {
		if inUse(d, t) {
			out = append(out, t)
		}
	}
	return out
}
