package torrentclient

import (
	"slices"
	"strings"
	"time"
)

// What is wrong with a torrent on its tracker, under qui's names for them.
const (
	Unregistered = "unregistered"  // the tracker no longer has it
	TrackerDown  = "tracker_down"  // no answer from the tracker
	TrackerError = "tracker_error" // the tracker refused the announce
)

// NewTorrent is how long a torrent may be unknown to its tracker: some take a
// while to list a new upload.
const NewTorrent = time.Hour

// SaysGone: the message is one a tracker gives for a torrent it doesn't have,
// or the reason it was deleted for, which some give instead.
func SaysGone(msg string) bool {
	msg = strings.ToLower(msg)
	// Said of the account or the client, not the torrent.
	if containsAny(msg, "passkey", "torrent pass", "torrent_pass", "user", "account", "client", "peer id") {
		return false
	}
	if containsAny(msg, "torrent", "infohash", "info hash", "info_hash") &&
		containsAny(msg, "not found", "not exist", "n't exist", "unknown", "deleted", "removed", "banned", "rejected",
			"introuvable", "nicht gefunden", "existiert nicht", "nem található", "não encontrado", "no encontrado") {
		return true
	}
	return containsAny(msg, "unregistered", "not registered", "nicht registriert", "não registrado", "no registrado",
		"not authorized for use", // opentracker
		"trump", "dupe", "nuked", "retitled", "upgraded", "repack available", "internal available",
		"season pack", "season uploaded", "pack is available", "packs are available")
}

// SaysDown: the message is about reaching the tracker, not from it.
func SaysDown(msg string) bool {
	return containsAny(strings.ToLower(msg), "timed out", "timeout", "did not properly respond", "unreachable", "no route",
		"connection refused", "actively refused", "connection reset", "forcibly closed", "end of file",
		"host not found", "no such host", "not known", "resolve", "no data", "ssl", "certificate", "handshake",
		"internal server error", "bad gateway", "service unavailable", "gateway time", "unknown http error",
		"maintenance", "offline", "tracker is down", "not open now")
}

func containsAny(s string, parts ...string) bool {
	return slices.ContainsFunc(parts, func(p string) bool { return strings.Contains(s, p) })
}
