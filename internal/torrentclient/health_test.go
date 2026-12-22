package torrentclient

import "testing"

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
		got := TrackerError
		switch {
		case SaysGone(msg):
			got = Unregistered
		case SaysDown(msg):
			got = TrackerDown
		}
		if got != want {
			t.Errorf("%q: %q, want %q", msg, got, want)
		}
	}
}

func TestRecall(t *testing.T) {
	var r Recall
	pass := func(health ...string) string {
		var list []Torrent
		for i, h := range health {
			if h != "gone" {
				list = append(list, Torrent{Hash: string(rune('a' + i)), Health: h})
			}
		}
		r.Fill(list)
		out := ""
		for _, t := range list {
			out += t.Hash + "=" + t.Health + " "
		}
		return out
	}
	for _, step := range []struct {
		health []string
		want   string
	}{
		{[]string{Unsure, Unregistered, TrackerDown}, "a= b=unregistered c=tracker_down "},
		{[]string{Unsure, Unsure, Unsure}, "a= b=unregistered c=tracker_down "},
		{[]string{Unsure, Unsure, ""}, "a= b=unregistered c= "},
		{[]string{Unsure, "gone", Unsure}, "a= c= "},
		{[]string{Unsure, Unsure, Unsure}, "a= b= c= "}, // added again
	} {
		if got := pass(step.health...); got != step.want {
			t.Errorf("%v: %s, want %s", step.health, got, step.want)
		}
	}
}
