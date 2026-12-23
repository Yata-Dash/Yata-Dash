package torrentclient

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/netguard"
)

// Policy: a torrent client runs on the user's own machine or network.
var Policy = netguard.Policy{AllowPrivate: true, PinOrigin: true}

const (
	QuickTimeout = 10 * time.Second
	ListTimeout  = time.Minute // thousands of torrents over a slow line
)

// What a list may hold, so an endless one can't exhaust memory. A torrent runs
// to 2 KB or so with its trackers, and only a fraction of that is kept.
const (
	MaxListBytes = 512 << 20
	MaxTorrents  = 500_000
)

var ErrTooMany = errors.New("more torrents than Yata reads")

// NewHTTP returns what a client is asked with. It keeps the session's cookie,
// and follows no redirect: none of their APIs redirects, so an address that
// does isn't quite the right one.
func NewHTTP() *http.Client {
	jar, _ := cookiejar.New(nil) // never fails without options
	web := netguard.Wrap(&http.Client{Jar: jar}, Policy)
	web.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return web
}

// Do sends a request and hands a good answer's body to read.
func Do(web *http.Client, req *http.Request, read func(io.Reader) error) error {
	resp, err := web.Do(req)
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
	case resp.StatusCode == http.StatusUnauthorized && resp.Header.Get("WWW-Authenticate") != "":
		return Challenge(resp.Header.Get("WWW-Authenticate"))
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return StatusError(resp.StatusCode)
	}
	return read(resp.Body)
}

// Expect reads the next token, which must be want. A reply cut short fails
// here rather than passing for a shorter list.
func Expect(dec *json.Decoder, want json.Delim) error {
	tok, err := dec.Token()
	if err != nil {
		return ReplyError(err)
	}
	if tok != want {
		return fmt.Errorf("%w: %v where %v belongs", ErrReply, tok, want)
	}
	return nil
}

// Value reads the next value into v.
func Value(dec *json.Decoder, v any) error {
	if err := dec.Decode(v); err != nil {
		return ReplyError(err)
	}
	return nil
}

// Object reads a JSON object, calling each with every key; each decodes the
// value that follows it.
func Object(dec *json.Decoder, each func(key string) error) error {
	if err := Expect(dec, '{'); err != nil {
		return err
	}
	return Members(dec, each)
}

// Members is Object from after its opening brace.
func Members(dec *json.Decoder, each func(key string) error) error {
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return ReplyError(err)
		}
		if err := each(tok.(string)); err != nil { // an object's keys are strings
			return err
		}
	}
	return Expect(dec, '}')
}

// ReplyError tells a reply that is wrong from a connection that broke while it
// was being read.
func ReplyError(err error) error {
	var syntax *json.SyntaxError
	var shape *json.UnmarshalTypeError
	if errors.As(err, &syntax) || errors.As(err, &shape) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("%w: %w", ErrReply, err)
	}
	return ErrUnreachable
}
