package defs

import (
	"strings"
	"testing"
)

// A site's former addresses find its def and lead to its present one, unless
// another def has that address now.
func TestMovedFrom(t *testing.T) {
	r, err := Load(writeDefs(t, nil, map[string]string{
		"types/plain.json": plainType,
		"trackers/a.json": `{"key":"a","name":"A","url":"https://a.example/","type":"plain",
			"aliases":["https://a-mirror.example"],"moved_from":["https://a-old.example","https://b.example"]}`,
		"trackers/b.json": `{"key":"b","name":"B","url":"https://b.example","type":"plain"}`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ url, key, now string }{
		{"https://a-old.example", "a", "https://a.example"},
		{" https://A-old.example/ ", "a", "https://a.example"},
		{"https://a-mirror.example", "a", "https://a-mirror.example"},
		{"https://a.example/", "a", "https://a.example/"},
		{"https://b.example", "b", "https://b.example"},
		{"https://c.example", "", "https://c.example"},
		{"", "", ""},
	} {
		if td, _ := r.TrackerByURL(tc.url); td.Key != tc.key {
			t.Errorf("TrackerByURL(%q) = %q, want %q", tc.url, td.Key, tc.key)
		}
		if got := r.CurrentURL(tc.url); got != tc.now {
			t.Errorf("CurrentURL(%q) = %q, want %q", tc.url, got, tc.now)
		}
	}
}

// Keys are sent to the address a site moved to, so it has to be a safe one.
func TestMovedFromNeedsASafeURL(t *testing.T) {
	for _, url := range []string{"http://a.example", "https://192.0.2.1", "a.example", "https://old.example"} {
		r, err := Load(writeDefs(t, nil, map[string]string{
			"types/plain.json": plainType,
			"trackers/a.json":  `{"key":"a","name":"A","url":"` + url + `","type":"plain","moved_from":["https://old.example/"]}`,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := r.Tracker("a"); ok {
			t.Errorf("%s: the def loaded", url)
		}
		if is := r.Issues(); len(is) != 1 || !strings.Contains(is[0].Error, "moved_from") {
			t.Errorf("%s: issues = %+v", url, is)
		}
	}
}
