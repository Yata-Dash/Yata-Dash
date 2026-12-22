package deluge

import (
	"encoding/json"

	tc "github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

// Bar returns the bar's numbers as of now.
func (c *Client) Bar() (tc.Bar, error) {
	c.bar.Lock()
	defer c.bar.Unlock()
	if !c.bar.readAt.IsZero() && c.now().Sub(c.bar.readAt) < tc.BarFresh {
		return c.bar.now, nil
	}
	bar, err := c.readBar()
	if err == ErrDaemon { // it said so itself, so it isn't a daemon that failed
		if err = c.connected(); err == nil {
			bar, err = c.readBar()
		}
	}
	if err != nil {
		return tc.Bar{}, err
	}
	c.bar.now, c.bar.readAt = bar, c.now()
	return bar, nil
}

// readBar asks what the Web UI's own page asks every two seconds.
func (c *Client) readBar() (tc.Bar, error) {
	var (
		on    bool
		bar   tc.Bar
		stats struct {
			Download      float64 `json:"download_rate"` // bytes a second
			Upload        float64 `json:"upload_rate"`
			DownloadLimit float64 `json:"max_download"` // KiB a second; -1 = none
			UploadLimit   float64 `json:"max_upload"`
			Incoming      any     `json:"has_incoming_connections"` // true or 1
			FreeSpace     *int64  `json:"free_space"`               // -1 when it can't tell
		}
	)
	err := c.call("web.update_ui", tc.QuickTimeout, func(dec *json.Decoder) error {
		on, bar = false, tc.Bar{}
		_, err := objectOrNull(dec, func(key string) error {
			switch key {
			case "connected":
				return tc.Value(dec, &on)
			case "stats":
				return tc.Value(dec, &stats)
			case "torrents":
				_, err := objectOrNull(dec, func(string) error {
					var t entry
					if err := tc.Value(dec, &t); err != nil {
						return err
					}
					word := state(t.State, t.Finished)
					if t.State == "Queued" { // most are, with its own limits, and its page says so
						word = "queued"
					}
					bar.Count(word, int64(t.Wanted))
					return nil
				})
				return err
			}
			var skip json.RawMessage
			return tc.Value(dec, &skip)
		})
		return err
	}, []string{"state", "is_finished", "total_wanted"}, map[string]any{})
	if err != nil {
		return tc.Bar{}, err
	}
	if !on {
		return tc.Bar{}, ErrDaemon
	}
	limit := func(kib float64) int64 { return int64(max(kib, 0) * 1024) }
	bar.DownloadSpeed, bar.UploadSpeed = int64(stats.Download), int64(stats.Upload)
	bar.DownloadLimit, bar.UploadLimit = limit(stats.DownloadLimit), limit(stats.UploadLimit)
	if stats.FreeSpace != nil && *stats.FreeSpace >= 0 {
		bar.FreeSpace = stats.FreeSpace
	}
	bar.Connection = "firewalled"
	if stats.Incoming == true || stats.Incoming == 1.0 {
		bar.Connection = "connected"
	}
	return bar, nil
}
