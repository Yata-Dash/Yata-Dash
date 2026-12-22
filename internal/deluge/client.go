// Package deluge reads a Deluge (1.3 and later) through its Web UI, which
// stands between Yata and the daemon that has the torrents. It changes nothing
// there, except that it connects a Web UI that lost its only daemon again.
package deluge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	tc "github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

const (
	// ErrNotDeluge: something else answers at that address.
	ErrNotDeluge tc.Error = "not_deluge"
	// ErrDaemon: the Web UI answers, the daemon behind it doesn't.
	ErrDaemon tc.Error = "daemon_offline"
	// ErrChoose: the Web UI isn't connected, and has no daemon or several to
	// choose from.
	ErrChoose tc.Error = "daemon_not_chosen"

	errSignedOut tc.Error = "signed_out" // the Web UI doesn't know the session
)

// daemonWait is how long a daemon that didn't answer is left alone.
const daemonWait = 30 * time.Second

// Client is a torrentclient.Client.
type Client struct {
	conf tc.Config
	http *http.Client
	now  func() time.Time

	auth    sync.Mutex
	session int  // logins that worked so far
	refused bool // the password was turned down: a new Client is what tries again

	daemon   sync.Mutex
	offline  error // why the last try to connect it failed
	failedAt time.Time

	health tc.Recall

	bar struct {
		sync.Mutex
		now    tc.Bar
		readAt time.Time
	}
}

// New returns a client for conf, whose Username is not used. Nothing is
// contacted yet.
func New(conf tc.Config) *Client {
	web := tc.NewHTTP()
	web.Jar = &cookies{}
	return &Client{conf: conf, http: web, now: time.Now}
}

// cookies keeps the session's cookie, whatever path it is for: with a "base"
// set for a reverse proxy, Deluge limits it to that, also when it is asked
// directly. The client asks one address only and follows no redirect.
type cookies struct {
	mu   sync.Mutex
	held []*http.Cookie
}

func (c *cookies) SetCookies(_ *url.URL, set []*http.Cookie) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held = set
}

func (c *cookies) Cookies(*url.URL) []*http.Cookie {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.held
}

// Version signs in and returns the daemon's version, "2.2.0".
func (c *Client) Version() (string, error) {
	if err := c.connected(); err != nil {
		return "", err
	}
	var v string
	err := c.ask("daemon.get_version", &v)
	if errors.Is(err, ErrDaemon) {
		err = c.ask("daemon.info", &v) // what 1.3 calls it
	}
	return v, err
}

// connected makes sure the Web UI is connected to its daemon. It isn't after
// the daemon restarted, until someone opens it and picks the daemon again;
// where there is only one to pick, Yata does. Asked for torrents without one,
// a Web UI may never answer.
func (c *Client) connected() error {
	c.daemon.Lock()
	defer c.daemon.Unlock()
	on, err := c.isConnected()
	if err != nil || on {
		return err
	}
	if c.offline != nil && c.now().Sub(c.failedAt) < daemonWait {
		return c.offline
	}
	c.offline, c.failedAt = c.connectOnly(), c.now()
	return c.offline
}

func (c *Client) isConnected() (on bool, err error) {
	err = c.ask("web.connected", &on)
	return on, err
}

func (c *Client) connectOnly() error {
	var daemons [][]any // each starts with its ID
	if err := c.ask("web.get_hosts", &daemons); err != nil {
		return err
	}
	if len(daemons) != 1 || len(daemons[0]) == 0 {
		return ErrChoose
	}
	// 1.3 doesn't answer when the daemon doesn't, and 2 answers the same
	// either way.
	err := c.ask("web.connect", nil, daemons[0][0])
	if err != nil && !errors.Is(err, tc.ErrUnreachable) {
		return err
	}
	on, err := c.isConnected()
	if err == nil && !on {
		err = ErrDaemon
	}
	return err
}

// ask calls a method that answers with something small, and reads it into v.
func (c *Client) ask(method string, v any, params ...any) error {
	var skip json.RawMessage
	if v == nil {
		v = &skip
	}
	return c.call(method, tc.QuickTimeout, func(dec *json.Decoder) error { return tc.Value(dec, v) }, params...)
}

// call calls a method with a session, signing in when there is none, or when
// the Web UI no longer knows it: they end after an hour unused. result reads
// the answer, which is null when the call failed.
func (c *Client) call(method string, timeout time.Duration, result func(*json.Decoder) error, params ...any) error {
	session, err := c.signIn(0)
	if err != nil {
		return err
	}
	err = c.request(method, timeout, result, params...)
	if !errors.Is(err, errSignedOut) {
		return err
	}
	if _, err := c.signIn(session); err != nil {
		return err
	}
	return c.request(method, timeout, result, params...)
}

// signIn makes sure there is a session newer than stale, and returns its number.
func (c *Client) signIn(stale int) (int, error) {
	c.auth.Lock()
	defer c.auth.Unlock()
	if c.refused {
		return 0, tc.ErrLogin
	}
	if c.session > stale {
		return c.session, nil
	}
	var in *bool
	err := c.request("auth.login", tc.QuickTimeout, func(dec *json.Decoder) error { return tc.Value(dec, &in) }, c.conf.Password)
	switch {
	case errors.Is(err, tc.ErrReply), errors.Is(err, ErrDaemon), err == nil && in == nil:
		return 0, ErrNotDeluge
	case err != nil:
		return 0, err
	case !*in:
		c.refused = true
		return 0, tc.ErrLogin
	}
	c.session++
	return c.session, nil
}

// request sends one call. The Web UI answers all of them with 200, and says in
// the answer whether it worked.
func (c *Client) request(method string, timeout time.Duration, result func(*json.Decoder) error, params ...any) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if params == nil {
		params = []any{}
	}
	body, err := json.Marshal(map[string]any{"id": 1, "method": method, "params": params})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.conf.URL, "/")+"/json", bytes.NewReader(body))
	if err != nil {
		return tc.ErrUnreachable
	}
	req.Header.Set("Content-Type", "application/json")
	err = tc.Do(c.http, req, func(r io.Reader) error {
		var refusal *struct {
			Code int `json:"code"`
		}
		dec := json.NewDecoder(io.LimitReader(r, tc.MaxListBytes))
		err := tc.Object(dec, func(key string) error {
			switch key {
			case "result":
				return result(dec)
			case "error":
				return tc.Value(dec, &refusal)
			}
			var skip json.RawMessage
			return tc.Value(dec, &skip)
		})
		switch {
		case err != nil || refusal == nil:
			return err
		case refusal.Code == 1:
			return errSignedOut
		}
		// "Unknown method" too: it only knows the daemon's while connected.
		// Its message stays out: it could hold anything, and this is logged.
		return fmt.Errorf("%w: %s: error %d", ErrDaemon, method, refusal.Code)
	})
	if errors.Is(err, tc.StatusError(http.StatusNotFound)) || errors.Is(err, tc.StatusError(http.StatusMethodNotAllowed)) {
		return ErrNotDeluge
	}
	return err
}

// objectOrNull is tc.Object for one that may be null, which it reports.
func objectOrNull(dec *json.Decoder, each func(key string) error) (null bool, err error) {
	tok, err := dec.Token()
	switch {
	case err != nil:
		return false, tc.ReplyError(err)
	case tok == nil:
		return true, nil
	case tok != json.Delim('{'):
		return false, fmt.Errorf("%w: %v where an object belongs", tc.ErrReply, tok)
	}
	return false, tc.Members(dec, each)
}
