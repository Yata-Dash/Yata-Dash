package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/parse"
)

// qui's torrent list, read whole: the torrents of one instance with what
// qBittorrent knows of each.

// quiPageSize keeps a page well inside netguard.MaxResponseBytes: a torrent
// runs to a couple of KB. qui allows 2000.
const quiPageSize = 1000

// quiMaxPages stops a qui that never reaches its own total.
const quiMaxPages = 500

// quiTorrent is the part of a torrent Yata reads. The names are qBittorrent's
// own, which qui passes through, bar the last two, which qui adds. For a
// qBittorrent read directly, Yata works the health out itself.
type quiTorrent struct {
	Hash          string  `json:"hash"`
	Name          string  `json:"name"`
	Tracker       string  `json:"tracker"` // the announce URL in use
	TrackersCount int     `json:"trackers_count"`
	State         string  `json:"state"`
	Progress      float64 `json:"progress"`
	Size          int64   `json:"size"`
	TotalSize     int64   `json:"total_size"` // files not chosen included
	Downloaded    int64   `json:"downloaded"`
	Ratio         float64 `json:"ratio"`
	SeedingTime   int64   `json:"seeding_time"` // seconds
	AddedOn       int64   `json:"added_on"`
	Health        string  `json:"tracker_health"`
	Helper        string  `json:"qui_helper"` // set on torrents qui made for itself
}

// quiTorrentPage is the (partial) shape of GET /api/instances/{id}/torrents.
// The status counts cover the whole instance, whatever the page.
type quiTorrentPage struct {
	Total    int          `json:"total"`
	Torrents []quiTorrent `json:"torrents"`
	Counts   struct {
		Status map[string]int `json:"status"`
	} `json:"counts"`
}

func quiTorrentsPage(base, key string, id, page, limit int) (quiTorrentPage, error) {
	var data quiTorrentPage
	// Oldest first, so one added while the pages are read lands on the last.
	body, _, err := quiFetch(fmt.Sprintf("%s/api/instances/%d/torrents?page=%d&limit=%d&sort=added_on&order=asc",
		base, id, page, limit), key)
	if err != nil {
		return data, err
	}
	return data, json.Unmarshal(body, &data)
}

// quiAllTorrents returns every torrent of an instance, given its first page:
// an empty list, not nil, when it has none.
func quiAllTorrents(base, key string, id int, first quiTorrentPage) ([]quiTorrent, error) {
	out := []quiTorrent{}
	seen := map[string]bool{}
	read := 0
	for page, data := 0, first; ; {
		for _, t := range data.Torrents {
			if !seen[t.Hash] {
				seen[t.Hash] = true
				out = append(out, t)
			}
		}
		read += len(data.Torrents)
		if read >= data.Total || len(data.Torrents) == 0 {
			return out, nil
		}
		if page++; page >= quiMaxPages {
			return nil, fmt.Errorf("gave up after %d of %d torrents", read, data.Total)
		}
		next, err := quiTorrentsPage(base, key, id, page, quiPageSize)
		if err != nil {
			return nil, err
		}
		if next.Total < data.Total {
			// Those after a removed one move up a place, so the pages miss one.
			return nil, errors.New("torrents were removed while the list was read")
		}
		data = next
	}
}

// seeding reports whether the tracker should be counting this torrent as
// seeded. A queued one isn't announced, and an unregistered one isn't there.
func (t quiTorrent) seeding() bool {
	if t.Helper != "" || t.Health == "unregistered" {
		return false
	}
	switch t.State {
	case "uploading", "stalledUP", "forcedUP", "checkingUP":
		return true
	case "moving":
		return t.Progress >= 1
	}
	return false
}

// host is the announce host, or "" when qui named no tracker.
func (t quiTorrent) host() string { return normalizeHost(hostOfURL(t.Tracker)) }

// quiSeeded is what one instance is seeding, for how long it has seeded
// everything it has, and what it downloaded.
type quiSeeded struct {
	hosts     map[string]int64 // announce host → bytes
	unsure    map[string]int64 // announce host ("" = not known) → bytes that may belong in hosts
	times     map[string]quiSeedTimes
	downloads map[string][]quiTorrent // still registered with the tracker
}

// quiSeedTimes is enough to average seed times over more than one host.
type quiSeedTimes struct{ seconds, torrents int64 }

func (a quiSeedTimes) plus(b quiSeedTimes) quiSeedTimes {
	return quiSeedTimes{a.seconds + b.seconds, a.torrents + b.torrents}
}

func quiSeededBy(torrents []quiTorrent) *quiSeeded {
	s := &quiSeeded{hosts: map[string]int64{}, unsure: map[string]int64{}, times: map[string]quiSeedTimes{},
		downloads: map[string][]quiTorrent{}}
	for _, t := range torrents {
		if h := t.host(); h != "" && t.Helper == "" && t.Health != "unregistered" && t.downloaded() {
			s.downloads[h] = append(s.downloads[h], t)
		}
		// Stopped and unfinished ones too: a tracker's average has them in.
		if h := t.host(); h != "" && t.Helper == "" && t.State != "checkingResumeData" {
			s.times[h] = s.times[h].plus(quiSeedTimes{t.SeedingTime, 1})
		}
		switch h := t.host(); {
		case t.State == "checkingResumeData": // qBittorrent is starting up
			s.unsure[h] += t.Size
		case !t.seeding():
		case h != "":
			s.hosts[h] += t.Size
		case t.TrackersCount > 0:
			// qBittorrent 4 names no tracker while none of them answers.
			s.unsure[""] += t.Size
		}
	}
	return s
}

// on is what is being seeded on the tracker these hosts belong to, and how
// much more may be.
func (s *quiSeeded) on(hosts []string) (size, unsure int64) {
	for h, n := range s.hosts {
		if matchesAny(h, hosts) {
			size += n
		}
	}
	for h, n := range s.unsure {
		if h == "" || matchesAny(h, hosts) {
			unsure += n
		}
	}
	return size, unsure
}

// timesOn is the seed times on the tracker these hosts belong to.
func (s *quiSeeded) timesOn(hosts []string) (times quiSeedTimes) {
	for h, n := range s.times {
		if matchesAny(h, hosts) {
			times = times.plus(n)
		}
	}
	return times
}

// withinQUISeed: the stored seed size is above what was just read, by no more
// than the bytes qui couldn't account for.
func withinQUISeed(stored any, size, unsure int64) bool {
	if unsure == 0 {
		return false
	}
	g := parse.SizeToGiB(fmt.Sprint(stored))
	if g == nil {
		return false
	}
	have := *g * (1 << 30)
	// The stored text is rounded, hence the 1%.
	return have > float64(size) && have <= float64(size+unsure)*1.01
}

// errQUIRefused: an older qui, or a key not allowed to read them.
var errQUIRefused = errors.New("not available to this key")

// quiCustomizations returns the domains qui's tracker customizations put
// together, one list each.
func quiCustomizations(base, key string) ([][]string, error) {
	body, status, err := quiFetch(base+"/api/tracker-customizations", key)
	if err != nil {
		switch status {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			return nil, errQUIRefused
		}
		return nil, err
	}
	var list []struct {
		Domains []string `json:"domains"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, err
	}
	out := make([][]string, 0, len(list))
	for _, c := range list {
		out = append(out, c.Domains)
	}
	return out, nil
}

// quiSeedHosts returns the domains each tracker announces on: those it is
// known by, and those qui groups with one of them, unless another tracker here
// is known by it.
func quiSeedHosts(d *Deps, groups [][]string) map[string][]string {
	trackers := d.Cfg.Trackers()
	own := map[string][]string{}
	for _, t := range trackers {
		own[t.ID] = trackerSiteHosts(d, t.URL)
	}
	out := map[string][]string{}
	for _, t := range trackers {
		hosts := slices.Clone(own[t.ID])
		for _, group := range groups {
			if !slices.ContainsFunc(group, func(dom string) bool { return matchesAny(normalizeHost(dom), own[t.ID]) }) {
				continue
			}
			for _, dom := range group {
				dom = normalizeHost(dom)
				taken := slices.ContainsFunc(trackers, func(o models.Tracker) bool {
					return o.ID != t.ID && matchesAny(dom, own[o.ID])
				})
				if dom != "" && !taken {
					hosts = append(hosts, dom)
				}
			}
		}
		out[t.ID] = hosts
	}
	return out
}
