package qbittorrent

import (
	"encoding/json"
	"io"

	tc "github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

// entry is the part of a torrent Yata reads, under qBittorrent's own names.
type entry struct {
	Hash          string    `json:"hash"`
	Name          string    `json:"name"`
	Tracker       string    `json:"tracker"` // the announce URL in use
	TrackersCount int       `json:"trackers_count"`
	State         string    `json:"state"`
	Progress      float64   `json:"progress"`
	Size          int64     `json:"size"`       // -1 for a magnet link still looking for its files
	TotalSize     int64     `json:"total_size"` // files not chosen included
	Downloaded    int64     `json:"downloaded"`
	Ratio         float64   `json:"ratio"`
	SeedingTime   int64     `json:"seeding_time"` // seconds
	AddedOn       int64     `json:"added_on"`
	Trackers      []tracker `json:"trackers"` // nil before 5.1, which can't list them
}

// tracker is one of a torrent's trackers and how its last announce went.
type tracker struct {
	Status  int    `json:"status"`
	Message string `json:"msg"`
}

// Torrents returns every torrent.
//
// In one request: before 5.3 an offset past the end starts over from the
// first torrent, and a page costs qBittorrent as much as the whole list.
func (c *Client) Torrents() (tc.List, error) {
	var out tc.List
	now := c.now()
	err := c.get("torrents/info?includeTrackers=true", tc.ListTimeout, func(r io.Reader) error {
		out = tc.List{}
		dec := json.NewDecoder(io.LimitReader(r, tc.MaxListBytes))
		if err := tc.Expect(dec, '['); err != nil {
			return err
		}
		for dec.More() {
			var t entry
			if err := tc.Value(dec, &t); err != nil {
				return err
			}
			out.NoHealth = out.NoHealth || t.Trackers == nil
			out.Torrents = append(out.Torrents, tc.Torrent{Hash: t.Hash, Name: t.Name, Tracker: t.Tracker,
				TrackersCount: t.TrackersCount, State: t.State, Progress: t.Progress, Size: t.Size, TotalSize: t.TotalSize,
				Downloaded: t.Downloaded, Ratio: t.Ratio, SeedingTime: t.SeedingTime, AddedOn: t.AddedOn, Health: t.health(now)})
			if len(out.Torrents) > tc.MaxTorrents {
				return tc.ErrTooMany
			}
		}
		return tc.Expect(dec, ']')
	})
	if err != nil {
		return tc.List{}, err
	}
	c.health.Fill(out.Torrents)
	return out, nil
}
