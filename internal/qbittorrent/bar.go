package qbittorrent

import (
	"encoding/json"
	"io"
	"strconv"
	"sync"
	"time"

	tc "github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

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

// Bar returns the bar's numbers as of now.
func (c *Client) Bar() (tc.Bar, error) {
	b := &c.bar
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.readAt.IsZero() || c.now().Sub(b.readAt) >= tc.BarFresh {
		if err := c.syncBar(b); err != nil {
			return tc.Bar{}, err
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
	err := c.get("sync/maindata?rid="+strconv.Itoa(b.rid), tc.ListTimeout, func(r io.Reader) error {
		rid, full, changed, removed, server = 0, false, map[string]change{}, nil, b.server
		dec := json.NewDecoder(io.LimitReader(r, tc.MaxListBytes))
		value := func(v any) error { return tc.Value(dec, v) }
		return tc.Object(dec, func(key string) error {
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
				return tc.Object(dec, func(hash string) error {
					var t change
					if err := value(&t); err != nil {
						return err
					}
					if changed[hash] = t; len(changed) > tc.MaxTorrents {
						return tc.ErrTooMany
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

func (b *barState) sum() tc.Bar {
	s := b.server
	out := tc.Bar{Connection: s.Connection, DownloadSpeed: s.DownloadSpeed, UploadSpeed: s.UploadSpeed,
		DownloadLimit: s.DownloadLimit, UploadLimit: s.UploadLimit, AltLimits: s.AltLimits, Ratio: s.Ratio}
	// It works the free space out in the background, and says 0 or less until
	// it has.
	if s.FreeSpace > 0 {
		out.FreeSpace = &s.FreeSpace
	}
	for _, t := range b.torrents {
		out.Count(t.State, t.Size)
	}
	return out
}
