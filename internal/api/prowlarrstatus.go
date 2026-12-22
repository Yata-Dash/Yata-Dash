package api

import (
	"slices"
	"sync"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/notify"
)

// Which trackers Prowlarr has stopped using, for the alert rules. After an
// error it leaves an indexer alone, for a minute at first and after more of
// them for up to a day, and lists it as blocked meanwhile.

// indexerBlock is one tracker Prowlarr is leaving alone.
type indexerBlock struct {
	since time.Time // the first of the errors
	until time.Time // when Prowlarr may try it again
	gone  bool      // the last refresh no longer listed it
}

// indexerBlocks holds them by tracker ID, as of the last refresh cycle.
type indexerBlocks struct {
	mu   sync.Mutex
	byID map[string]indexerBlock
}

// refreshProwlarr asks Prowlarr which indexers it has blocked. Only for an
// alert rule that is on, and with the connection saved by an import.
func refreshProwlarr(d *Deps) {
	set := d.Cfg.Settings()
	wanted := set.ProwlarrURL != "" && set.ProwlarrAPIKey != "" &&
		slices.ContainsFunc(d.Cfg.Notifications().Rules, func(r models.AlertRule) bool {
			return r.Enabled && slices.ContainsFunc(r.Conditions, func(c models.Condition) bool {
				return c.Field == notify.FieldProwlarrFailing
			})
		})
	var now map[string]indexerBlock
	if wanted {
		var err error
		if now, err = prowlarrBlocks(d, set); err != nil {
			// What is known stays, so that Prowlarr restarting doesn't end an
			// alert and raise it again.
			d.logWarnf("prowlarr: could not read which indexers it has stopped using: %v", err)
			return
		}
	}
	d.blocks.mu.Lock()
	defer d.blocks.mu.Unlock()
	if wanted {
		// A block ends when its time is up, and the next error starts another:
		// one refresh between the two is not a recovery.
		for id, b := range d.blocks.byID {
			if _, listed := now[id]; !listed && !b.gone {
				b.gone = true
				now[id] = b
			}
		}
	}
	d.blocks.byID = now
}

// prowlarrBlocks is the configured trackers Prowlarr is leaving alone now.
func prowlarrBlocks(d *Deps, set models.Settings) (map[string]indexerBlock, error) {
	out := map[string]indexerBlock{}
	var blocked []struct {
		IndexerID     int       `json:"indexerId"`
		DisabledTill  time.Time `json:"disabledTill"`
		RecentFailure time.Time `json:"mostRecentFailure"`
		FirstFailure  time.Time `json:"initialFailure"`
	}
	if err := prowlarrGet(set.ProwlarrURL, set.ProwlarrAPIKey, "indexerstatus", &blocked); err != nil || len(blocked) == 0 {
		return out, err
	}
	byIndexer := map[int]indexerBlock{}
	for _, b := range blocked {
		since := b.FirstFailure
		if since.IsZero() {
			since = b.RecentFailure
		}
		if !since.IsZero() {
			byIndexer[b.IndexerID] = indexerBlock{since: since, until: b.DisabledTill}
		}
	}
	var indexers []indexerFromProwlarr
	if err := prowlarrGet(set.ProwlarrURL, set.ProwlarrAPIKey, "indexer", &indexers); err != nil {
		return nil, err
	}
	working := map[string]bool{} // through another indexer for the same tracker
	for _, ix := range indexers {
		if !ix.Enable || ix.usenet() || ix.baseURL() == "" {
			continue
		}
		b, isBlocked := byIndexer[ix.ID]
		for _, t := range d.Cfg.Trackers() {
			if !d.sameTracker(t.URL, ix.baseURL()) {
				continue
			}
			if !isBlocked {
				working[t.ID] = true
			} else if was, ok := out[t.ID]; !ok || b.until.Before(was.until) {
				out[t.ID] = b
			}
		}
	}
	for id := range working {
		delete(out, id)
	}
	return out, nil
}

// sameTracker reports whether two addresses are one tracker's: the same host,
// or two that one definition covers.
func (d *Deps) sameTracker(a, b string) bool {
	if normHost(a) == normHost(b) {
		return true
	}
	defA, okA := d.Reg.TrackerByURL(a)
	defB, okB := d.Reg.TrackerByURL(b)
	return okA && okB && defA.Key == defB.Key
}

// addProwlarrSignal fills in how long Prowlarr has had errors from a tracker
// it is leaving alone.
func addProwlarrSignal(d *Deps, t models.Tracker, tc *notify.TrendContext) {
	d.blocks.mu.Lock()
	defer d.blocks.mu.Unlock()
	if b, ok := d.blocks.byID[t.ID]; ok {
		hours := time.Since(b.since).Hours()
		tc.ProwlarrFailingHours, tc.ProwlarrRetry = &hours, b.until
	}
}
