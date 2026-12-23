package defbundle

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

var sample = Bundle{
	App: "Beta-20990101", Commit: "abc", Published: time.Date(2099, 1, 2, 3, 4, 5, 0, time.UTC),
	Files: map[string]string{"trackers/a.json": "{}\n"},
	Older: map[string][]string{"trackers/a.json": {"1"}, "trackers/gone.json": {"2"}},
}

func TestSealAndOpen(t *testing.T) {
	pub, priv := newKey(t)
	file, err := Seal(sample, priv)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Open(file, []ed25519.PublicKey{pub})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*got, sample) {
		t.Fatalf("got %+v, want %+v", *got, sample)
	}
}

func TestOpenRefuses(t *testing.T) {
	pub, priv := newKey(t)
	_, stranger := newKey(t)
	keys := []ed25519.PublicKey{pub}
	seal := func(b Bundle, k ed25519.PrivateKey) []byte {
		file, err := Seal(b, k)
		if err != nil {
			t.Fatal(err)
		}
		return file
	}
	good := seal(sample, priv)
	rewrite := func(change func(*envelope)) []byte {
		var e envelope
		if err := json.Unmarshal(good, &e); err != nil {
			t.Fatal(err)
		}
		change(&e)
		out, _ := json.Marshal(e)
		return out
	}
	var other envelope
	if err := json.Unmarshal(seal(Bundle{App: "x", Published: sample.Published, Files: sample.Files}, stranger), &other); err != nil {
		t.Fatal(err)
	}

	untrusted := map[string][]byte{
		"someone else's key":           seal(sample, stranger),
		"no signature":                 rewrite(func(e *envelope) { e.Signatures = nil }),
		"changed contents":             rewrite(func(e *envelope) { e.Contents = other.Contents }),
		"a signature of the bare data": rewrite(func(e *envelope) { e.Signatures = [][]byte{ed25519.Sign(priv, e.Contents)} }),
	}
	for name, file := range untrusted {
		if _, err := Open(file, keys); !errors.Is(err, ErrUntrusted) {
			t.Errorf("%s: %v, want ErrUntrusted", name, err)
		}
	}
	if _, err := Open(good, nil); !errors.Is(err, ErrUntrusted) {
		t.Errorf("with no keys at all: %v, want ErrUntrusted", err)
	}
	for name, file := range map[string][]byte{
		"not JSON":     []byte("404: Not Found"),
		"cut short":    good[:len(good)/2],
		"empty bundle": seal(Bundle{}, priv),
	} {
		if b, err := Open(file, keys); err == nil {
			t.Errorf("%s: opened as %+v", name, b)
		}
	}
}

// A key is replaced by signing with both for a while: a Yata that knows only
// one of them, either one, accepts the file.
func TestOpenTakesEitherKey(t *testing.T) {
	oldPub, oldPriv := newKey(t)
	newPub, newPriv := newKey(t)
	file, err := Seal(sample, oldPriv, newPriv)
	if err != nil {
		t.Fatal(err)
	}
	for name, k := range map[string]ed25519.PublicKey{"old": oldPub, "new": newPub} {
		if _, err := Open(file, []ed25519.PublicKey{k}); err != nil {
			t.Errorf("knowing only the %s key: %v", name, err)
		}
	}
}

// The ids are git's, and don't depend on the checkout's line endings.
func TestID(t *testing.T) {
	const want = "ce013625030ba8dba906f756967f9e9ca394464a" // printf 'hello\n' | git hash-object --stdin
	for _, s := range []string{"hello\n", "hello\r\n"} {
		if got := ID([]byte(s)); got != want {
			t.Errorf("ID(%q) = %s, want %s", s, got, want)
		}
	}
}

func TestTrustedKeysDecode(t *testing.T) {
	if got := len(Trusted()); got != len(trusted) {
		t.Errorf("%d keys, want %d", got, len(trusted))
	}
	if strings.Contains(FileName, "/") {
		t.Error("the file name is used as one on disk")
	}
}
