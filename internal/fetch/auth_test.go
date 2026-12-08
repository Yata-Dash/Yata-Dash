package fetch

import (
	"net/http"
	"testing"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
)

// An auth_method Yata doesn't know stops the request before it is sent,
// rather than sending it with no credentials. Load-time validation skips such
// a def; this is the backstop behind it.
func TestUnknownAuthMethodIsRefused(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "https://t.example/api", nil)
	if err != nil {
		t.Fatal(err)
	}
	api := &defs.CustomAPI{Path: "/api", AuthMethod: "api_key_heder"}
	ferr := applyCustomAuth(req, api, models.Tracker{URL: "https://t.example", APIKey: "k"})
	if ferr == nil || ferr.Kind != "no_def" {
		t.Fatalf("applyCustomAuth = %+v, want a no_def error", ferr)
	}

	// Every method the defs package accepts is one the fetcher handles.
	for _, m := range defs.AuthMethods {
		api := &defs.CustomAPI{Path: "/api", AuthMethod: m, CookieName: "sid", JSONRPCMethod: "user.get"}
		req, _ := http.NewRequest(http.MethodGet, "https://t.example/api", nil)
		if ferr := applyCustomAuth(req, api, models.Tracker{APIKey: "k", SessionCookie: "c"}); ferr != nil {
			t.Errorf("%s: %+v", m, ferr)
		}
	}
}
