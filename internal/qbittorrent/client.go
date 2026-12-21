// Package qbittorrent reads a qBittorrent over its Web API (4.1 and later).
// It changes nothing there.
package qbittorrent

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/netguard"
)

// Policy: qBittorrent runs on the user's own machine or network.
var Policy = netguard.Policy{AllowPrivate: true, PinOrigin: true}

// Errors are short codes: the page has the words for each.
var (
	ErrUnreachable = errors.New("connection_error")
	// ErrRedirected: the address sends Yata to another one.
	ErrRedirected = errors.New("redirected")
	// ErrCertificate: its HTTPS certificate isn't one this machine trusts.
	ErrCertificate = errors.New("bad_certificate")
	// ErrLogin: the username and password were turned down.
	ErrLogin = errors.New("login_refused")
	// ErrBlocked: too many wrong logins came from Yata's address.
	ErrBlocked = errors.New("login_blocked")
	// ErrKey: the API key was turned down, or this version takes none.
	ErrKey = errors.New("key_refused")
	// ErrLoginNeeded: it wants a username and password, and one is missing.
	ErrLoginNeeded = errors.New("login_needed")
	// ErrNotQBittorrent: something else answers at that address.
	ErrNotQBittorrent = errors.New("not_qbittorrent")
	// ErrReply: an answer cut short, or not in the shape it should be.
	ErrReply = errors.New("bad_reply")
)

// Code is the short code of an error this package returned, without details.
func Code(err error) string {
	for _, known := range []error{ErrRedirected, ErrCertificate, ErrLogin, ErrBlocked, ErrKey, ErrLoginNeeded, ErrNotQBittorrent, ErrReply} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	if status := StatusError(0); errors.As(err, &status) {
		return status.Error()
	}
	return ErrUnreachable.Error()
}

// StatusError is any other refusal.
type StatusError int

func (e StatusError) Error() string { return fmt.Sprintf("http_%d", int(e)) }

const (
	quickTimeout = 10 * time.Second
	listTimeout  = time.Minute // thousands of torrents over a slow line
	// blockedWait is how long a blocked login is left alone. Trying again
	// while blocked doesn't extend it; qBittorrent's default is an hour.
	blockedWait = 10 * time.Minute
	// keyPrefix starts every API key qBittorrent makes (5.2 and later).
	keyPrefix = "qbt_"
)

// Config is where a qBittorrent is and how to get in. Password may be an API
// key, which needs no username; both are blank for one that lets Yata's
// address in without a login.
type Config struct{ URL, Username, Password string }

// Client reads one qBittorrent. Safe for concurrent use. Its session is kept,
// so one Client should be used for as long as the Config stays the same.
type Client struct {
	conf Config
	http *http.Client
	now  func() time.Time

	// A few wrong logins (five, by default) block the address they came from
	// for an hour, so a login that was turned down isn't tried again: a new
	// Client is what tries again.
	auth      sync.Mutex
	session   int   // logins that worked so far
	refused   error // ErrLogin or ErrBlocked
	refusedAt time.Time

	bar barState
}

// New returns a client for conf. Nothing is contacted yet.
func New(conf Config) *Client {
	jar, _ := cookiejar.New(nil) // never fails without options
	web := netguard.Wrap(&http.Client{Jar: jar}, Policy)
	// Its API never redirects: an address that does isn't quite the right one.
	web.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{conf: conf, http: web, now: time.Now}
}

// Config is what the client was made with.
func (c *Client) Config() Config { return c.conf }

func (c *Client) usesKey() bool { return strings.HasPrefix(c.conf.Password, keyPrefix) }

var versionRe = regexp.MustCompile(`^v?\d+\.\d+[\w.+-]*$`)

// Version signs in and returns qBittorrent's version, "v5.1.4".
func (c *Client) Version() (string, error) {
	var v string
	err := c.get("app/version", quickTimeout, func(r io.Reader) error {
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
		if errors.Is(err, StatusError(http.StatusForbidden)) {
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
	if !errors.Is(err, StatusError(http.StatusForbidden)) {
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
	err := c.request(http.MethodPost, "auth/login", form, quickTimeout, func(r io.Reader) error {
		// Before 5.2 a wrong login is answered with 200 and "Fails."
		b, err := netguard.ReadLimited(r, 1<<10)
		if err != nil {
			return ErrNotQBittorrent
		}
		if strings.HasPrefix(string(b), "Fails") {
			return ErrLogin
		}
		return nil
	})
	switch {
	case errors.Is(err, StatusError(http.StatusUnauthorized)):
		err = ErrLogin
	case errors.Is(err, StatusError(http.StatusForbidden)):
		err = ErrBlocked
	}
	c.refused = nil
	if err == ErrLogin || err == ErrBlocked {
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
		return ErrUnreachable
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if c.usesKey() {
		req.Header.Set("Authorization", "Bearer "+c.conf.Password)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var cert *tls.CertificateVerificationError
		if errors.As(err, &cert) {
			return ErrCertificate
		}
		return ErrUnreachable // the error itself names the address
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return ErrRedirected
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotQBittorrent
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return StatusError(resp.StatusCode)
	}
	return read(resp.Body)
}
