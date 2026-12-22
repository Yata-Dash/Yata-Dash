package deluge

import (
	"encoding/json"
	"strings"
	"time"

	tc "github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

// entry is the part of a torrent Yata reads, under Deluge's own names. Its
// numbers are whole in some versions and not in others.
type entry struct {
	Name        string  `json:"name"`
	State       string  `json:"state"`
	Finished    bool    `json:"is_finished"`
	Progress    float64 `json:"progress"` // 0 to 100
	Wanted      float64 `json:"total_wanted"`
	TotalSize   float64 `json:"total_size"` // files not wanted included
	Downloaded  float64 `json:"all_time_download"`
	Ratio       float64 `json:"ratio"`        // -1 = infinite
	SeedingTime float64 `json:"seeding_time"` // seconds
	Added       float64 `json:"time_added"`
	Private     bool    `json:"private"`
	// Tracker is the last one that worked, also when it no longer does; ""
	// when none has since Deluge started.
	Tracker  string `json:"tracker"`
	Trackers []struct {
		URL string `json:"url"`
	} `json:"trackers"`
	// TrackerStatus is the last thing any of its trackers did.
	TrackerStatus string `json:"tracker_status"`
}

var entryKeys = []string{"name", "state", "is_finished", "progress", "total_wanted", "total_size", "all_time_download",
	"ratio", "seeding_time", "time_added", "private", "tracker", "trackers", "tracker_status"}

// Torrents returns every torrent.
func (c *Client) Torrents() (tc.List, error) {
	if err := c.connected(); err != nil {
		return tc.List{}, err
	}
	var out tc.List
	missing := true // until a list comes
	now := c.now()
	err := c.call("core.get_torrents_status", tc.ListTimeout, func(dec *json.Decoder) (err error) {
		out = tc.List{}
		missing, err = objectOrNull(dec, func(hash string) error {
			var t entry
			if err := tc.Value(dec, &t); err != nil {
				return err
			}
			if out.Torrents = append(out.Torrents, t.torrent(hash, now)); len(out.Torrents) > tc.MaxTorrents {
				return tc.ErrTooMany
			}
			return nil
		})
		return err
	}, map[string]any{}, entryKeys)
	if err == nil && missing {
		err = tc.ErrReply // not a list of none
	}
	if err != nil {
		return tc.List{}, err
	}
	c.health.Fill(out.Torrents)
	return out, nil
}

func (t entry) torrent(hash string, now time.Time) tc.Torrent {
	tracker := t.Tracker
	if tracker == "" && len(t.Trackers) > 0 {
		tracker = t.Trackers[0].URL
	}
	return tc.Torrent{Hash: hash, Name: t.Name, Tracker: tracker, TrackersCount: len(t.Trackers),
		State: state(t.State, t.Finished), Progress: t.Progress / 100, Size: int64(t.Wanted), TotalSize: int64(t.TotalSize),
		Downloaded: int64(t.Downloaded), Ratio: t.Ratio, SeedingTime: int64(t.SeedingTime), AddedOn: int64(t.Added),
		Health: t.health(now)}
}

// state is qBittorrent's word for one of Deluge's.
func state(word string, finished bool) string {
	either := func(up, down string) string {
		if finished {
			return up
		}
		return down
	}
	switch word {
	case "Seeding":
		return "uploading"
	case "Downloading", "Allocating":
		return "downloading"
	case "Queued": // not announced either
		return either("queuedUP", "queuedDL")
	case "Paused":
		return either("stoppedUP", "stoppedDL")
	case "Checking":
		// Finished or not isn't known until it is done, as with a torrent
		// qBittorrent is still loading.
		return "checkingResumeData"
	case "Moving":
		return "moving"
	case "Error":
		return "error"
	}
	return "unknown"
}

// health is what is wrong with the torrent on its tracker.
//
// Deluge keeps one line per torrent, about whichever of its trackers did
// something last, and doesn't say which.
func (t entry) health(now time.Time) string {
	status := t.TrackerStatus
	if i := strings.Index(status, "Error: "); i >= 0 { // 1.3 puts the tracker's host before it
		status = status[i:]
	}
	msg, failed := strings.CutPrefix(status, "Error: ")
	several := len(t.Trackers) > 1
	switch {
	case !failed && (status == "" || strings.HasSuffix(status, "Announce Sent")):
		return tc.Unsure // not asked since Deluge started, or being asked: the last answer is gone
	case !failed:
		return ""
	case tc.SaysGone(msg):
		// Public torrents list trackers that never had them.
		if several && !t.Private || now.Sub(time.Unix(int64(t.Added), 0)) < tc.NewTorrent {
			return ""
		}
		return tc.Unregistered
	case several && t.Tracker != "":
		return "" // another one works, or did
	case tc.SaysDown(msg):
		return tc.TrackerDown
	}
	return tc.TrackerError
}
