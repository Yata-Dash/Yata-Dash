package fetch

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// TestTrackerMessageMasksCredentials: a tracker that quotes a credential back
// may send it as it got it or escaped for a URL, in whatever way its language
// escapes.
func TestTrackerMessageMasksCredentials(t *testing.T) {
	const key, cookie = "ab+c/d=9 é.x", "session=s3cr3t; uid=7"
	tracker := models.Tracker{APIKey: " " + key + " ", SessionCookie: cookie}
	for name, quoted := range map[string]string{
		"as sent":             key,
		"query-escaped":       url.QueryEscape(key),
		"path-escaped":        url.PathEscape(key),
		"lower-case hex":      "ab%2bc%2fd%3d9%20%c3%a9.x",
		"only slashes left":   "ab%2Bc/d%3D9%20%C3%A9.x",
		"the cookie":          cookie,
		"the cookie, escaped": url.QueryEscape(cookie),
	} {
		if got := trackerMessage(" invalid key "+quoted+", try again ", tracker); got != "invalid key [redacted], try again" {
			t.Errorf("%s: %q", name, got)
		}
	}
	// Only the whole credential: part of one is ordinary text.
	if got := trackerMessage("ab+c is not d=9", tracker); got != "ab+c is not d=9" {
		t.Errorf("masked ordinary text: %q", got)
	}
	// Too long for a pattern: still masked as sent.
	long := strings.Repeat("x=", 10<<10)
	if got := trackerMessage("bad "+long, models.Tracker{SessionCookie: long}); got != "bad [redacted]" {
		t.Errorf("a %d-byte cookie came back in the message", len(long))
	}
	if got := trackerMessage("no key sent", models.Tracker{}); got != "no key sent" {
		t.Errorf("with no credentials: %q", got)
	}
}

// TestGazelleErrorMasksTheKey: a Gazelle failure's text reaches the log and
// the UI too.
func TestGazelleErrorMasksTheKey(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"status":"failure","error":"bad key %s"}`, r.Header.Get("Authorization"))
	}))
	defer ts.Close()

	_, ferr := NewClient(gazelleJSONRegistry(t, ts.URL), "").Fetch(models.Tracker{URL: ts.URL, Type: "gazelle_json", APIKey: "sample-key-1"})
	if ferr == nil || ferr.Kind != "api_error" {
		t.Fatalf("Fetch error = %v, want api_error", ferr)
	}
	if got := ferr.Error(); strings.Contains(got, "sample-key-1") || !strings.Contains(got, "bad key [redacted]") {
		t.Errorf("error = %q", got)
	}
}
