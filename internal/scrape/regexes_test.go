package scrape

import (
	"maps"
	"strconv"
	"testing"
	"time"
)

// TestParseUSDateTimeZoneSuffix: a known zone suffix shifts the result and is
// stripped.
func TestParseUSDateTimeZoneSuffix(t *testing.T) {
	utc := parseUSDateTime("01/02/2026 15:04")
	if want := time.Date(2026, 1, 2, 15, 4, 0, 0, time.UTC).Unix(); utc != want {
		t.Fatalf("parseUSDateTime = %d, want %d", utc, want)
	}
	if got := parseUSDateTime("01/02/2026 15:04 EST"); got != utc+5*3600 {
		t.Errorf("EST: got %d, want %d", got, utc+5*3600)
	}
	if got := parseUSDateTime("01/02/2026 15:04 UTC"); got != utc {
		t.Errorf("UTC: got %d, want %d", got, utc)
	}
}

// TestTrackerLabelsReplaceGenericOnes: a page with two averages, where the
// def says the one under an unusual name is the one its ranks use.
func TestTrackerLabelsReplaceGenericOnes(t *testing.T) {
	raw := `<html><body>
<div class="card"><div class="card__label">Average seedtime</div><div class="card__value">6M 2W</div></div>
<div class="mini"><div class="mini__label"><abbr title="All torrents"> Avg of everything </abbr></div><div class="mini__value">5M 1D 22h</div></div>
</body></html>`
	for name, tc := range map[string]struct {
		extra map[string]string
		want  map[string]string
	}{
		"generic": {nil, map[string]string{"avg_seed_time": "6M 2W"}},
		"the def's": {
			map[string]string{"avg of everything": "avg_seed_time", "average seedtime": "active_avg_seed_time"},
			map[string]string{"avg_seed_time": "5M 1D 22h", "active_avg_seed_time": "6M 2W"},
		},
	} {
		if got := ExtractFromHTML(raw, Spec{ExtraLabels: tc.extra}); !maps.Equal(got, tc.want) {
			t.Errorf("%s labels read %v, want %v", name, got, tc.want)
		}
	}
}

// TestExtractStatsHoistedPatterns covers the registration <time> and
// promoTime fallback paths.
func TestExtractStatsHoistedPatterns(t *testing.T) {
	raw := `<html><body>
<time class="profile__registration" datetime="2024-05-06 12:00:00">6 May 2024</time>
<div class="special-event-alert"><strong>Freeleech</strong></div>
<script>var x = { promoTime: new Date('2026-01-02T15:04:05Z') };</script>
</body></html>`
	got := extractStats(raw, map[string]string{}, "")
	if got["join_date"] != "2024-05-06" {
		t.Errorf("join_date = %q, want 2024-05-06", got["join_date"])
	}
	want := strconv.FormatInt(time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC).Unix(), 10)
	if got["active_event_ends_at"] != want {
		t.Errorf("active_event_ends_at = %q, want %s", got["active_event_ends_at"], want)
	}

	// A datetime that is not an ISO date must not be taken as the join date.
	bad := extractStats(`<time class="profile__registration" datetime="yesterday">x</time>`, map[string]string{}, "")
	if bad["join_date"] != "" {
		t.Errorf("join_date from non-ISO datetime = %q, want empty", bad["join_date"])
	}
}

func BenchmarkParseUSDateTime(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		parseUSDateTime("01/02/2026 03:04 PM EST")
	}
}
