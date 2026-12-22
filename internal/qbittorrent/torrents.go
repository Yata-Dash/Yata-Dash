package qbittorrent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Torrent is the part of a torrent Yata reads, under qBittorrent's own names.
type Torrent struct {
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
	Trackers      []Tracker `json:"trackers"` // nil before 5.1, which can't list them
}

// Tracker is one of a torrent's trackers and how its last announce went.
type Tracker struct {
	URL     string `json:"url"`
	Status  int    `json:"status"`
	Message string `json:"msg"`
}

// What a list may hold, so an endless one can't exhaust memory. A torrent runs
// to 2 KB or so with its trackers, and only a fraction of that is kept.
const (
	maxListBytes = 512 << 20
	maxTorrents  = 500_000
)

var errTooMany = errors.New("more torrents than Yata reads")

// Torrents returns every torrent.
//
// In one request: before 5.3 an offset past the end starts over from the
// first torrent, and a page costs qBittorrent as much as the whole list.
func (c *Client) Torrents() ([]Torrent, error) {
	var out []Torrent
	err := c.get("torrents/info?includeTrackers=true", listTimeout, func(r io.Reader) error {
		out = []Torrent{}
		dec := json.NewDecoder(io.LimitReader(r, maxListBytes))
		if err := expect(dec, '['); err != nil {
			return err
		}
		for dec.More() {
			var t Torrent
			if err := dec.Decode(&t); err != nil {
				return replyError(err)
			}
			if out = append(out, t); len(out) > maxTorrents {
				return errTooMany
			}
		}
		return expect(dec, ']')
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// expect reads the next token, which must be want. A reply cut short fails
// here rather than passing for a shorter list.
func expect(dec *json.Decoder, want json.Delim) error {
	tok, err := dec.Token()
	if err != nil {
		return replyError(err)
	}
	if tok != want {
		return fmt.Errorf("%w: %v where %v belongs", ErrReply, tok, want)
	}
	return nil
}

// replyError tells a reply that is wrong from a connection that broke while it
// was being read.
func replyError(err error) error {
	var syntax *json.SyntaxError
	var shape *json.UnmarshalTypeError
	if errors.As(err, &syntax) || errors.As(err, &shape) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("%w: %w", ErrReply, err)
	}
	return ErrUnreachable
}

// object reads a JSON object, calling each with every key; each decodes the
// value that follows it.
func object(dec *json.Decoder, each func(key string) error) error {
	if err := expect(dec, '{'); err != nil {
		return err
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return replyError(err)
		}
		if err := each(tok.(string)); err != nil { // an object's keys are strings
			return err
		}
	}
	return expect(dec, '}')
}
