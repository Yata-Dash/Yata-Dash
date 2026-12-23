// Package defbundle is the signed file that brings newer definitions and
// pathways data to a Yata between releases. tools/defbundle builds and signs
// it, an update check downloads it, and package defs lays it over the installed
// definitions folder.
//
// It is signed because a definition decides which address a tracker's key is
// sent to. Nothing in a file is looked at before its signature is checked.
package defbundle

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// FileName is what the file is called, published and on disk. A change that a
// Yata already released can't read needs a new name, so that Yata keeps
// finding a file it can.
const FileName = "definitions-v1.json"

// MaxSize is the largest file read, and maxUnpacked the largest contents. The
// real ones are about 0.1 and 0.8 MB.
const (
	MaxSize     = 8 << 20
	maxUnpacked = 32 << 20
)

// trusted are the public halves, in base64, of the keys a file may be signed
// with. To replace a key, release a Yata that has both, then sign with both
// until few people are on an older one. Empty turns definition updates off.
var trusted = []string{
	"4LzI83lnAbIKIppE8se4JORdpUE5nwbQ+WyBvIFc5zI=", // December 2026
}

// Trusted returns the keys this Yata accepts.
func Trusted() []ed25519.PublicKey {
	var out []ed25519.PublicKey
	for _, s := range trusted {
		key, err := base64.StdEncoding.DecodeString(s)
		if err != nil || len(key) != ed25519.PublicKeySize {
			panic("defbundle: not a public key: " + s) // a test decodes them all
		}
		out = append(out, key)
	}
	return out
}

// Bundle is the contents. Paths are relative to the definitions folder, with
// forward slashes: "trackers/<key>.json".
type Bundle struct {
	// App is the version of the Yata whose source this was built from. One
	// older than the running Yata has older definitions than it came with.
	App       string    `json:"app"`
	Commit    string    `json:"commit"`
	Published time.Time `json:"published"`
	// Files are the current definitions, by path.
	Files map[string]string `json:"files"`
	// Older are the IDs (see ID) of every earlier version of each file. A path
	// that isn't in Files was removed.
	Older map[string][]string `json:"older"`
}

// envelope is the file itself.
type envelope struct {
	Signatures [][]byte `json:"signatures"`
	Contents   []byte   `json:"contents"` // the Bundle, as gzipped JSON
}

// signedText is what is signed: the contents, and what they are, so that a
// signature made with the same key for something else never fits.
func signedText(contents []byte) []byte {
	return append([]byte("yata "+FileName+"\n"), contents...)
}

// Seal packs a bundle and signs it with each key.
func Seal(b Bundle, keys ...ed25519.PrivateKey) ([]byte, error) {
	if len(keys) == 0 {
		return nil, errors.New("no key to sign with")
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	var packed bytes.Buffer
	zw, err := gzip.NewWriterLevel(&packed, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	e := envelope{Contents: packed.Bytes()}
	for _, k := range keys {
		e.Signatures = append(e.Signatures, ed25519.Sign(k, signedText(e.Contents)))
	}
	return json.Marshal(e)
}

// ErrUntrusted is a file without a signature from a key this Yata trusts.
var ErrUntrusted = errors.New("it isn't signed with a key this Yata trusts")

// Open checks a file's signature against the keys and unpacks it.
func Open(file []byte, keys []ed25519.PublicKey) (*Bundle, error) {
	var e envelope
	if err := json.Unmarshal(file, &e); err != nil {
		return nil, fmt.Errorf("it isn't a definitions file: %w", err)
	}
	if !signedByAny(e, keys) {
		return nil, ErrUntrusted
	}
	zr, err := gzip.NewReader(bytes.NewReader(e.Contents))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(zr, maxUnpacked))
	if err != nil {
		return nil, err
	}
	var b Bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, err
	}
	if b.App == "" || b.Published.IsZero() || len(b.Files) == 0 {
		return nil, errors.New("it is incomplete")
	}
	return &b, nil
}

func signedByAny(e envelope, keys []ed25519.PublicKey) bool {
	text := signedText(e.Contents)
	for _, k := range keys {
		for _, sig := range e.Signatures {
			if ed25519.Verify(k, text, sig) {
				return true
			}
		}
	}
	return false
}

// ID is git's id for a file's contents, whatever its line endings, so that
// tools/defbundle can list a file's earlier versions from the repo's history.
func ID(contents []byte) string {
	lf := bytes.ReplaceAll(contents, []byte("\r\n"), []byte("\n"))
	h := sha1.New() // git's choice; it only recognises files, it protects nothing
	fmt.Fprintf(h, "blob %d\x00", len(lf))
	h.Write(lf)
	return hex.EncodeToString(h.Sum(nil))
}
