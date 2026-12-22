package qbittorrent

import (
	"testing"
	"time"

	tc "github.com/Yata-Dash/Yata-Dash/internal/torrentclient"
)

func TestHealth(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	const notYet, updating = 1, 3
	gone, down, no := "tc.Unregistered torrent", "timed out", "Rate limit exceeded"
	for _, is := range []struct {
		name     string
		want     string
		age      time.Duration
		trackers []tracker
	}{
		{"no trackers", "", 48 * time.Hour, nil},
		{"working", "", 48 * time.Hour, []tracker{{Status: trackerWorking}}},
		{"working, with an old message", "", 48 * time.Hour, []tracker{{Status: trackerWorking, Message: gone}}},
		{"one of two works", "", 48 * time.Hour, []tracker{{Status: trackerNotWorking, Message: gone}, {Status: trackerWorking}}},
		{"not contacted yet", "", 48 * time.Hour, []tracker{{Status: notYet}}},
		{"gone", tc.Unregistered, 48 * time.Hour, []tracker{{Status: trackerNotWorking, Message: gone}}},
		{"gone, being asked again", tc.Unregistered, 48 * time.Hour, []tracker{{Status: updating, Message: gone}}},
		{"gone from one, the other not asked", tc.Unregistered, 48 * time.Hour, []tracker{{Status: trackerRefused, Message: gone}, {Status: notYet}}},
		{"gone from one, the other down", tc.Unregistered, 48 * time.Hour, []tracker{{Status: trackerUnreachable, Message: down}, {Status: trackerRefused, Message: gone}}},
		{"just added, not listed yet", "", 59 * time.Minute, []tracker{{Status: trackerRefused, Message: gone}}},
		{"an hour old", tc.Unregistered, time.Hour, []tracker{{Status: trackerRefused, Message: gone}}},
		{"down", tc.TrackerDown, 0, []tracker{{Status: trackerNotWorking, Message: down}}},
		{"unreachable, in another language", tc.TrackerDown, 0, []tracker{{Status: trackerUnreachable, Message: "Zeitüberschreitung"}}},
		// It retries every few minutes, and one that doesn't answer takes twenty
		// seconds of that: a count that dropped meanwhile would alert again.
		{"down, being asked again", tc.TrackerDown, 0, []tracker{{Status: updating, Message: down}}},
		{"down, the other being asked", "", 0, []tracker{{Status: trackerNotWorking, Message: down}, {Status: updating}}},
		{"asked again, after a word from a working tracker", "", 0, []tracker{{Status: updating, Message: no}}},
		{"refused", tc.TrackerError, 0, []tracker{{Status: trackerRefused, Message: no}}},
		{"one down, one refused", tc.TrackerDown, 0, []tracker{{Status: trackerRefused, Message: no}, {Status: trackerUnreachable}}},
		{"one refused, one not asked", "", 0, []tracker{{Status: trackerRefused, Message: no}, {Status: notYet}}},
	} {
		tor := entry{AddedOn: now.Add(-is.age).Unix(), Trackers: is.trackers}
		if got := tor.health(now); got != is.want {
			t.Errorf("%s: %q, want %q", is.name, got, is.want)
		}
	}
}
