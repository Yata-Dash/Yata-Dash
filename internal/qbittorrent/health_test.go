package qbittorrent

import (
	"testing"
	"time"
)

// What trackers and libraries say, and what it means for the torrent.
func TestWhatAnAnswerMeans(t *testing.T) {
	for msg, want := range map[string]string{
		"Unregistered torrent":                                            Unregistered,
		"unregistered torrent pass.":                                      TrackerError, // the account's key
		"Torrent not registered with this tracker.":                       Unregistered,
		"InfoHash not found.":                                             Unregistered,
		"Torrent not found":                                               Unregistered,
		"This torrent does not exist":                                     Unregistered,
		"Torrent has been deleted.":                                       Unregistered,
		"Requested download is not authorized for use with this tracker.": Unregistered,
		"Trumped: a better one was uploaded":                              Unregistered,
		"Dupe":                                                            Unregistered,
		"Complete season uploaded":                                        Unregistered,
		"Torrent introuvable":                                             Unregistered,

		"Passkey does not exist! Please Re-download the .torrent":           TrackerError,
		"Your account is not enabled! ( Current `banned` )":                 TrackerError,
		"Client Made-Up/1.0 is not acceptable! Please check our Blacklist.": TrackerError,
		"User not found":      TrackerError,
		"Rate limit exceeded": TrackerError,
		"":                    TrackerError,
		"You cannot seed the same torrent from more than 3 locations.": TrackerError,

		"timed out":          TrackerDown,
		"Connection refused": TrackerDown,
		"No connection could be made because the target machine actively refused it":                              TrackerDown,
		"A connection attempt failed because the connected party did not properly respond after a period of time": TrackerDown,
		"No such host is known":         TrackerDown,
		"Host not found":                TrackerDown,
		"Bad Gateway":                   TrackerDown,
		"Service Unavailable":           TrackerDown,
		"(unknown HTTP error)":          TrackerDown,
		"This Tracker is not open now.": TrackerDown,
	} {
		tor := Torrent{Trackers: []Tracker{{Status: trackerNotWorking, Message: msg}}}
		if got := tor.Health(time.Now()); got != want {
			t.Errorf("%q: %q, want %q", msg, got, want)
		}
	}
}

func TestHealth(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	const notYet, updating = 1, 3
	gone, down, no := "Unregistered torrent", "timed out", "Rate limit exceeded"
	for _, tc := range []struct {
		name     string
		want     string
		age      time.Duration
		trackers []Tracker
	}{
		{"no trackers", "", 48 * time.Hour, nil},
		{"working", "", 48 * time.Hour, []Tracker{{Status: trackerWorking}}},
		{"working, with an old message", "", 48 * time.Hour, []Tracker{{Status: trackerWorking, Message: gone}}},
		{"one of two works", "", 48 * time.Hour, []Tracker{{Status: trackerNotWorking, Message: gone}, {Status: trackerWorking}}},
		{"not contacted yet", "", 48 * time.Hour, []Tracker{{Status: notYet}}},
		{"gone", Unregistered, 48 * time.Hour, []Tracker{{Status: trackerNotWorking, Message: gone}}},
		{"gone, being asked again", Unregistered, 48 * time.Hour, []Tracker{{Status: updating, Message: gone}}},
		{"gone from one, the other not asked", Unregistered, 48 * time.Hour, []Tracker{{Status: trackerRefused, Message: gone}, {Status: notYet}}},
		{"gone from one, the other down", Unregistered, 48 * time.Hour, []Tracker{{Status: trackerUnreachable, Message: down}, {Status: trackerRefused, Message: gone}}},
		{"just added, not listed yet", "", 59 * time.Minute, []Tracker{{Status: trackerRefused, Message: gone}}},
		{"an hour old", Unregistered, time.Hour, []Tracker{{Status: trackerRefused, Message: gone}}},
		{"down", TrackerDown, 0, []Tracker{{Status: trackerNotWorking, Message: down}}},
		{"unreachable, in another language", TrackerDown, 0, []Tracker{{Status: trackerUnreachable, Message: "Zeitüberschreitung"}}},
		// It retries every few minutes, and one that doesn't answer takes twenty
		// seconds of that: a count that dropped meanwhile would alert again.
		{"down, being asked again", TrackerDown, 0, []Tracker{{Status: updating, Message: down}}},
		{"down, the other being asked", "", 0, []Tracker{{Status: trackerNotWorking, Message: down}, {Status: updating}}},
		{"asked again, after a word from a working tracker", "", 0, []Tracker{{Status: updating, Message: no}}},
		{"refused", TrackerError, 0, []Tracker{{Status: trackerRefused, Message: no}}},
		{"one down, one refused", TrackerDown, 0, []Tracker{{Status: trackerRefused, Message: no}, {Status: trackerUnreachable}}},
		{"one refused, one not asked", "", 0, []Tracker{{Status: trackerRefused, Message: no}, {Status: notYet}}},
	} {
		tor := Torrent{AddedOn: now.Add(-tc.age).Unix(), Trackers: tc.trackers}
		if got := tor.Health(now); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
