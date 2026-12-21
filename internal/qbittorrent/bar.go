package qbittorrent

import (
	"encoding/json"
	"io"
	"strconv"
	"sync"
	"time"
)

// Bar is what the dashboard's bar shows.
type Bar struct {
	Connection    string // connected, firewalled or disconnected
	DownloadSpeed int64  // bytes a second, as the limits
	UploadSpeed   int64
	DownloadLimit int64 // 0 = none
	UploadLimit   int64
	AltLimits     bool   // the alternative limits are on
	FreeSpace     *int64 // nil = not known yet
	Ratio         string // all-time, "-" when there is none

	Total, Seeding, Downloading, Paused, Checking, Errored int
	Size                                                   int64
}

// barState is a copy of what qBittorrent's own page would be showing. After
// the first answer qBittorrent sends only what changed since the last.
type barState struct {
	mu       sync.Mutex
	rid      int // the last answer's number; 0 asks for everything
	torrents map[string]barTorrent
	server   barServer
	readAt   time.Time
}

type barTorrent struct {
	State string
	Size  int64
}

type barServer struct {
	Connection    string `json:"connection_status"`
	DownloadSpeed int64  `json:"dl_info_speed"`
	UploadSpeed   int64  `json:"up_info_speed"`
	DownloadLimit int64  `json:"dl_rate_limit"`
	UploadLimit   int64  `json:"up_rate_limit"`
	AltLimits     bool   `json:"use_alt_speed_limits"`
	FreeSpace     int64  `json:"free_space_on_disk"`
	Ratio         string `json:"global_ratio"`
}

// barFresh is how long an answer serves: several open pages ask at once.
const barFresh = 900 * time.Millisecond

// Bar returns the bar's numbers as of now.
func (c *Client) Bar() (Bar, error) {
	b := &c.bar
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.readAt.IsZero() || c.now().Sub(b.readAt) >= barFresh {
		if err := c.syncBar(b); err != nil {
			return Bar{}, err
		}
		b.readAt = c.now()
	}
	return b.sum(), nil
}

// syncBar brings b up to date. Nothing in it changes unless the whole answer
// was read.
func (c *Client) syncBar(b *barState) error {
	type change struct {
		State *string `json:"state"`
		Size  *int64  `json:"size"`
	}
	var (
		rid     int
		full    bool
		changed map[string]change
		removed []string
		server  barServer
	)
	err := c.get("sync/maindata?rid="+strconv.Itoa(b.rid), listTimeout, func(r io.Reader) error {
		rid, full, changed, removed, server = 0, false, map[string]change{}, nil, b.server
		dec := json.NewDecoder(io.LimitReader(r, maxListBytes))
		value := func(v any) error {
			if err := dec.Decode(v); err != nil {
				return replyError(err)
			}
			return nil
		}
		return object(dec, func(key string) error {
			switch key {
			case "rid":
				return value(&rid)
			case "full_update":
				return value(&full)
			case "server_state":
				return value(&server) // onto what is known: only what changed is sent
			case "torrents_removed":
				return value(&removed)
			case "torrents":
				return object(dec, func(hash string) error {
					var t change
					if err := value(&t); err != nil {
						return err
					}
					if changed[hash] = t; len(changed) > maxTorrents {
						return errTooMany
					}
					return nil
				})
			}
			var skip json.RawMessage
			return value(&skip)
		})
	})
	if err != nil {
		return err
	}
	if full || b.torrents == nil {
		b.torrents = map[string]barTorrent{}
	}
	b.rid, b.server = rid, server
	for hash, t := range changed {
		now, known := b.torrents[hash]
		if !known && (t.State == nil || t.Size == nil) {
			b.rid = 0 // a change to one Yata never got: ask for everything next
			continue
		}
		if t.State != nil {
			now.State = *t.State
		}
		if t.Size != nil {
			now.Size = *t.Size
		}
		b.torrents[hash] = now
	}
	for _, hash := range removed {
		delete(b.torrents, hash)
	}
	return nil
}

func (b *barState) sum() Bar {
	s := b.server
	out := Bar{Connection: s.Connection, DownloadSpeed: s.DownloadSpeed, UploadSpeed: s.UploadSpeed,
		DownloadLimit: s.DownloadLimit, UploadLimit: s.UploadLimit, AltLimits: s.AltLimits, Ratio: s.Ratio,
		Total: len(b.torrents)}
	// It works the free space out in the background, and says 0 or less until
	// it has.
	if s.FreeSpace > 0 {
		out.FreeSpace = &s.FreeSpace
	}
	for _, t := range b.torrents {
		out.Size += max(t.Size, 0)
		switch t.State {
		case "uploading", "stalledUP", "forcedUP", "queuedUP":
			out.Seeding++
		case "downloading", "stalledDL", "forcedDL", "queuedDL", "metaDL", "forcedMetaDL":
			out.Downloading++
		case "stoppedUP", "stoppedDL", "pausedUP", "pausedDL": // "paused" before 5.0
			out.Paused++
		case "checkingUP", "checkingDL", "checkingResumeData":
			out.Checking++
		case "error", "missingFiles":
			out.Errored++
		}
	}
	return out
}
