// Package torrentclient is what the torrent clients Yata reads have in common:
// how a client is asked, what it answers with, and what a tracker's message
// about a torrent means. One package per client speaks its API.
package torrentclient

import "time"

// Config is where a client is and how to get in.
type Config struct{ URL, Username, Password string }

// Client reads one torrent client, and changes nothing there. Safe for
// concurrent use. Its session is kept, and whether its login was turned down,
// so one should be used for as long as the Config stays the same.
type Client interface {
	// Version signs in and returns the client's version.
	Version() (string, error)
	Torrents() (List, error)
	Bar() (Bar, error)
}

// List is every torrent of a client.
type List struct {
	Torrents []Torrent
	// NoHealth: this client can't say what its trackers answer.
	NoHealth bool
}

// Torrent is the part of a torrent Yata reads. The states are qBittorrent's.
type Torrent struct {
	Hash          string
	Name          string
	Tracker       string // the announce URL in use, "" when the client names none
	TrackersCount int
	State         string
	Progress      float64 // 0 to 1
	Size          int64   // of the files wanted; -1 for a magnet link still looking for them
	TotalSize     int64   // files not wanted included
	Downloaded    int64
	Ratio         float64
	SeedingTime   int64  // seconds
	AddedOn       int64  // unix seconds
	Health        string // what is wrong on its trackers: Unregistered, TrackerDown, TrackerError or ""
}

// Bar is what the dashboard's bar shows.
type Bar struct {
	Connection    string // connected, firewalled or disconnected
	DownloadSpeed int64  // bytes a second, as the limits
	UploadSpeed   int64
	DownloadLimit int64 // 0 = none
	UploadLimit   int64
	AltLimits     bool   // the alternative limits are on
	FreeSpace     *int64 // nil = not known yet
	Ratio         string // all-time; "" or "-" when there is none

	Total, Seeding, Downloading, Paused, Checking, Errored int
	Size                                                   int64
	// Queued: waiting their turn, for a client that doesn't count those as
	// seeding or downloading.
	Queued int
}

// Count adds a torrent to the bar's numbers.
func (b *Bar) Count(state string, size int64) {
	b.Total++
	b.Size += max(size, 0)
	switch state {
	case "uploading", "stalledUP", "forcedUP", "queuedUP":
		b.Seeding++
	case "downloading", "stalledDL", "forcedDL", "queuedDL", "metaDL", "forcedMetaDL":
		b.Downloading++
	case "stoppedUP", "stoppedDL", "pausedUP", "pausedDL": // "paused" before qBittorrent 5
		b.Paused++
	case "checkingUP", "checkingDL", "checkingResumeData":
		b.Checking++
	case "error", "missingFiles":
		b.Errored++
	case "queued":
		b.Queued++
	}
}

// BarFresh is how long a bar serves: several open pages ask at once.
const BarFresh = 900 * time.Millisecond
