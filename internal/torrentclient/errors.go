package torrentclient

import (
	"errors"
	"fmt"
	"net/http"
)

// Error is a short code: the page has the words for each.
type Error string

func (e Error) Error() string { return string(e) }

const (
	ErrUnreachable Error = "connection_error"
	// ErrRedirected: the address sends Yata to another one.
	ErrRedirected Error = "redirected"
	// ErrCertificate: its HTTPS certificate isn't one this machine trusts.
	ErrCertificate Error = "bad_certificate"
	// ErrLogin: the login was turned down.
	ErrLogin Error = "login_refused"
	// ErrReply: an answer cut short, or not in the shape it should be.
	ErrReply Error = "bad_reply"
)

// StatusError is any other refusal.
type StatusError int

func (e StatusError) Error() string { return fmt.Sprintf("http_%d", int(e)) }

// Challenge is a 401 that says which login it wants, in WWW-Authenticate.
type Challenge string

func (c Challenge) Error() string { return c.Unwrap().Error() }
func (c Challenge) Unwrap() error { return StatusError(http.StatusUnauthorized) }

// Code is the short code of an error a client returned, without details.
func Code(err error) string {
	var code Error
	var status StatusError
	switch {
	case errors.As(err, &code):
		return code.Error()
	case errors.As(err, &status):
		return status.Error()
	}
	return ErrUnreachable.Error()
}
