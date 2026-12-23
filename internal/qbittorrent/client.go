// Package qbittorrent reads a qBittorrent over its Web API (4.1 and later).
// It changes nothing there.
package qbittorrent

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/netguard"
	tc "github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

const (
	// ErrBlocked: too many wrong logins came from Yata's address.
	ErrBlocked tc.Error = "login_blocked"
	// ErrKey: the API key was turned down, or this version takes none.
	ErrKey tc.Error = "key_refused"
	// ErrLoginNeeded: it wants a username and password, and one is missing.
	ErrLoginNeeded tc.Error = "login_needed"
	// ErrAddress: it refuses the address Yata uses, which isn't among its
	// "Server domains".
	ErrAddress tc.Error = "address_refused"
	// ErrNotQBittorrent: something else answers at that address.
	ErrNotQBittorrent tc.Error = "not_qbittorrent"
)

const (
	// blockedWait is how long a blocked login is left alone. Trying again
	// while blocked doesn't extend it; qBittorrent's default is an hour.
	blockedWait = 10 * time.Minute
	// keyPrefix starts every API key qBittorrent makes (5.2 and later).
	keyPrefix = "qbt_"
)

// Client is a torrentclient.Client.
type Client struct {
	conf tc.Config
	http *http.Client
	now  func() time.Time

	// A few wrong logins (five, by default) block the address they came from
	// for an hour, so a login that was turned down isn't tried again: a new
	// Client is what tries again.
	auth      sync.Mutex
	session   int   // logins that worked so far
	refused   error // tc.ErrLogin or ErrBlocked
	refusedAt time.Time

	health tc.Recall
	bar    barState
}

// New returns a client for conf. Nothing is contacted yet. The password may be
// an API key, which needs no username; both are blank for a qBittorrent that
// lets Yata's address in without a login.
func New(conf tc.Config) *Client {
	return &Client{conf: conf, http: tc.NewHTTP(), now: time.Now}
}

func (c *Client) usesKey() bool { return strings.HasPrefix(c.conf.Password, keyPrefix) }

var versionRe = regexp.MustCompile(`^v?\d+\.\d+[\w.+-]*$`)

// Version signs in and returns qBittorrent's version, "v5.1.4".
func (c *Client) Version() (string, error) {
	var v string
	err := c.get("app/version", tc.QuickTimeout, func(r io.Reader) error {
		b, err := netguard.ReadLimited(r, 1<<10)
		v = strings.TrimSpace(string(b))
		if err != nil || !versionRe.MatchString(v) {
			return ErrNotQBittorrent
		}
		return nil
	})
	return v, err
}

// get reads an API path with a session, signing in when there is none, or when
// qBittorrent no longer knows it: they end when unused, and with a restart.
func (c *Client) get(path string, timeout time.Duration, read func(io.Reader) error) error {
	if c.usesKey() || c.conf.Username == "" {
		if !c.usesKey() && c.conf.Password != "" {
			return ErrLoginNeeded
		}
		err := c.request(http.MethodGet, path, nil, timeout, read)
		if errors.Is(err, tc.StatusError(http.StatusForbidden)) {
			if c.usesKey() {
				return ErrKey
			}
			return ErrLoginNeeded
		}
		return err
	}
	session, err := c.signIn(0)
	if err != nil {
		return err
	}
	err = c.request(http.MethodGet, path, nil, timeout, read)
	if !errors.Is(err, tc.StatusError(http.StatusForbidden)) {
		return err
	}
	if _, err := c.signIn(session); err != nil {
		return err
	}
	return c.request(http.MethodGet, path, nil, timeout, read)
}

// signIn makes sure there is a session newer than stale, and returns its number.
func (c *Client) signIn(stale int) (int, error) {
	c.auth.Lock()
	defer c.auth.Unlock()
	if c.refused != nil && (c.refused != ErrBlocked || c.now().Sub(c.refusedAt) < blockedWait) {
		return 0, c.refused
	}
	if c.session > stale {
		return c.session, nil
	}
	form := url.Values{"username": {c.conf.Username}, "password": {c.conf.Password}}
	err := c.request(http.MethodPost, "auth/login", form, tc.QuickTimeout, func(r io.Reader) error {
		// Before 5.2 a wrong login is answered with 200 and "Fails."
		b, err := netguard.ReadLimited(r, 1<<10)
		if err != nil {
			return ErrNotQBittorrent
		}
		if strings.HasPrefix(string(b), "Fails") {
			return tc.ErrLogin
		}
		return nil
	})
	switch {
	case errors.Is(err, tc.StatusError(http.StatusUnauthorized)):
		// From 5.2 this is a wrong login, and in any version a refused address.
		// Without a login, only the address is answered with 401.
		err = tc.ErrLogin
		probe := c.request(http.MethodGet, "app/version", nil, tc.QuickTimeout, func(io.Reader) error { return nil })
		if errors.Is(probe, ErrAddress) {
			err = ErrAddress
		}
	case errors.Is(err, tc.StatusError(http.StatusForbidden)):
		err = ErrBlocked
	}
	c.refused = nil
	if err == tc.ErrLogin || err == ErrBlocked {
		c.refused, c.refusedAt = err, c.now()
	}
	if err != nil {
		return 0, err
	}
	c.session++
	return c.session, nil
}

// request sends one request and hands a good answer's body to read. It sends
// neither Origin nor Referer: qBittorrent compares either with its own idea of
// its address, which a reverse proxy changes.
func (c *Client) request(method, path string, form url.Values, timeout time.Duration, read func(io.Reader) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.conf.URL, "/")+"/api/v2/"+path, body)
	if err != nil {
		return tc.ErrUnreachable
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if c.usesKey() {
		req.Header.Set("Authorization", "Bearer "+c.conf.Password)
	}
	err = tc.Do(c.http, req, read)
	switch {
	case errors.Is(err, tc.StatusError(http.StatusNotFound)):
		return ErrNotQBittorrent
	case errors.Is(err, tc.StatusError(http.StatusUnauthorized)) && path != "auth/login" && !c.usesKey():
		return ErrAddress // a key it doesn't know gets the same answer
	}
	return err
}
