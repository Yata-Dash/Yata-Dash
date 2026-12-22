package qbittorrent

import (
	"time"

	tc "github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

// Tracker states. Before 5.2 the last two are reported as the third.
const (
	trackerWorking     = 2
	trackerNotWorking  = 4
	trackerRefused     = 5
	trackerUnreachable = 6
)

// health returns what is wrong with the torrent on its trackers, "" when one
// of them works.
//
// qBittorrent doesn't say which torrents a tracker has dropped. It passes on
// what the tracker answered, and trackers word that each in their own way.
func (t entry) health(now time.Time) string {
	var gone, down, refused, waiting bool
	for _, tr := range t.Trackers {
		switch tr.Status {
		case trackerWorking:
			return ""
		case trackerNotWorking, trackerRefused, trackerUnreachable:
			switch {
			case tc.SaysGone(tr.Message):
				gone = true
			case tr.Status == trackerUnreachable || tc.SaysDown(tr.Message):
				down = true
			default:
				refused = true
			}
		default: // not contacted yet, or being contacted: then the message is the last answer
			switch {
			case tc.SaysGone(tr.Message):
				gone = true
			case tc.SaysDown(tr.Message):
				down = true
			default: // a refusal can't be told from a working tracker's notice
				waiting = true
			}
		}
	}
	switch {
	case gone && now.Sub(time.Unix(t.AddedOn, 0)) >= tc.NewTorrent:
		return tc.Unregistered
	case gone:
		return ""
	case waiting:
		return tc.Unsure
	case down:
		return tc.TrackerDown
	case refused:
		return tc.TrackerError
	}
	return ""
}
