package fetch

import "testing"

// TestJoinDateIsCutOnlyToADate: a datetime becomes its date; text that merely
// has a space or a T after ten characters isn't one and stays whole.
func TestJoinDateIsCutOnlyToADate(t *testing.T) {
	for in, want := range map[string]string{
		"2026-08-21":                      "2026-08-21",
		"2026-08-21T03:58:59.000+00:00":   "2026-08-21",
		"2026-08-21 03:58:59":             "2026-08-21",
		" 2026-08-21T03:58:59.000+00:00 ": "2026-08-21",
		"\t2026-08-21\n":                  "2026-08-21",
		"12 January 2026":                 "12 January 2026",
		"2026-99-99T00:00:00":             "2026-99-99T00:00:00",
		"":                                "",
	} {
		if got := normalizeCanonicalString("join_date", in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}
