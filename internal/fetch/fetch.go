// Package fetch retrieves tracker stats from APIs. The fetcher used for a
// tracker is selected by its type def's api.kind — all tracker-specific
// details (endpoints, auth, field mappings) come from the defs registry.
//
// Every fetcher returns a flat map of canonical field names → values. Field
// name normalisation (api_field_map) is applied here so downstream code only
// ever sees canonical names.
package fetch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/ident"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/netguard"
	"github.com/Yata-Dash/Yata-Dash/internal/parse"
	"github.com/Yata-Dash/Yata-Dash/internal/redact"
)

// Error classifies a fetch failure for the UI.
type Error struct {
	Kind string // no_key | no_cookie | no_username | no_def | timeout | connection_error | http_NNN | parse_error | api_error
	Err  error
}

// Error renders the failure with credentials removed. The underlying error is
// very often a *url.Error, whose message carries the full request URL — and
// for a def using api_key_query that URL contains the tracker's API key. This
// string reaches both the log and the tracker-test modal, so it is redacted
// here rather than trusting every consumer to remember.
func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s", e.Kind, redact.Error(e.Err))
	}
	return e.Kind
}

func errf(kind string, err error) *Error { return &Error{Kind: kind, Err: err} }

// Client fetches stats using definitions from the registry.
type Client struct {
	Registry *defs.Registry
	HTTP     *http.Client
	// HTTPDefBase is used only when a DEFINITION chose the destination rather
	// than the user — see DefBaseURLPolicy.
	HTTPDefBase  *http.Client
	TestDataPath string // path to test_data.json for demo trackers
}

// TrackerPolicy constrains where a tracker fetch may connect.
//
// The destination comes from a definition rather than from a request, so this
// guards a narrower surface than the integration endpoints do — but a
// definition is data, and community-contributed definitions are the direction
// of travel. What it enforces is the scheme (http/https only) and the
// addresses that are never a legitimate tracker: link-local, and so the cloud
// instance-metadata endpoint, plus multicast.
//
// Private addresses stay allowed HERE because this policy governs the URL the
// user typed when they added the tracker. Pointing Yata at an address on your
// own network is a decision about your own machine, and it is not hypothetical:
// a tracker reached over Tailscale resolves into 100.64.0.0/10, and one behind
// a personal domain with split-horizon DNS resolves to an RFC1918 address.
// Both are ordinary setups that a public-only policy would break, and neither
// instruction can arrive from a stranger.
//
// The half that CAN arrive from a stranger — a def's api.base_url — is held to
// DefBaseURLPolicy instead. That split is the point: the restriction lands on
// the input Yata does not control.
//
// Security: once a redirect leaves the tracker's origin, X-API-Key (which
// net/http doesn't strip) is dropped and a body replay (JSON-RPC key) refused.
var TrackerPolicy = netguard.Policy{
	AllowPrivate:      true,
	CredentialHeaders: trackerCredentialHeaders,
	PinBodyOrigin:     true,
}

// trackerCredentialHeaders are credential headers net/http doesn't strip on a
// cross-domain redirect (it already handles Authorization and Cookie).
var trackerCredentialHeaders = []string{"X-API-Key"}

// DefBaseURLPolicy constrains the one case where a DEFINITION, rather than the
// user, chooses the destination: `api.base_url`, which overrides the URL the
// user typed when they added the tracker.
//
// That override is legitimate — BTN's API is on a different hostname from its
// website — but it means a def file decides where Yata sends a request, and
// defs are data. Bundled ones are reviewed here; contributed ones are the
// direction of travel, and a `base_url` aimed at 192.168.1.1 in an otherwise
// correct-looking def is not something a reviewer checking field mappings
// would reliably catch.
//
// So this half gets no private allowance. A tracker's API is on the public
// internet by definition, which makes the restriction free: no legitimate def
// can want an address inside the user's house. The URL the USER typed keeps
// TrackerPolicy — pointing Yata at your own network is your decision to make,
// and unlike a def it cannot arrive from a stranger.
var DefBaseURLPolicy = netguard.Policy{
	CredentialHeaders: trackerCredentialHeaders,
	PinBodyOrigin:     true,
}

// NewClient builds a Client with a sane default HTTP timeout.
func NewClient(reg *defs.Registry, testDataPath string) *Client {
	return &Client{
		Registry:     reg,
		HTTP:         netguard.Client(30*time.Second, TrackerPolicy),
		HTTPDefBase:  netguard.Client(30*time.Second, DefBaseURLPolicy),
		TestDataPath: testDataPath,
	}
}

// defBaseClient returns the client for a def-chosen destination, falling back
// to building one so a hand-constructed Client cannot silently lose the
// restriction by leaving the field nil.
func (c *Client) defBaseClient() *http.Client {
	if c.HTTPDefBase != nil {
		return c.HTTPDefBase
	}
	return netguard.Client(30*time.Second, DefBaseURLPolicy)
}

// Fetch retrieves stats for one tracker, dispatching on the type's api.kind.
// The returned map uses canonical field names.
func (c *Client) Fetch(t models.Tracker) (map[string]any, *Error) {
	kind := c.Registry.APIKind(t.URL, t.Type)

	var data map[string]any
	var ferr *Error
	switch kind {
	case "demo":
		data, ferr = c.fetchDemo(t)
	case "gazelle_json":
		data, ferr = c.fetchGazelleJSON(t)
	case "gazelle_games":
		data, ferr = c.fetchGazelleGames(t)
	case "custom":
		data, ferr = c.fetchCustom(t)
	case "none":
		// Scrape-only, or a tracker with no definition and no type chosen yet:
		// an empty API layer either way, and no request made.
		return map[string]any{}, nil
	case "unit3d":
		data, ferr = c.fetchUnit3D(t)
	default:
		// A kind no fetcher handles is a mistake in the definition: say so,
		// rather than try another kind's endpoints and fail less clearly.
		return nil, errf("unknown_api_kind_"+kind, nil)
	}
	if ferr != nil {
		return nil, ferr
	}
	for _, k := range c.Registry.ResolveAPIDropFields(t.URL, t.Type) {
		delete(data, k)
	}
	fieldMap := c.Registry.ResolveAPIFieldMap(t.URL, t.Type)
	data = defs.NormalizeAPIFields(fieldMap, data)
	// Once more, now that every source has been merged and mapped: an extended
	// endpoint or a field map can also deliver active_events, and the list must
	// never reach the store unvalidated. Idempotent on an already-shaped list.
	normalizeActiveEvents(data)
	return dropNested(normalizeStrings(data)), nil
}

// dropNested removes list and object values from a fetcher's output. A stat
// is a single value: a nested one reaching the stat layer is stored, then
// listed on the tracker's page as "[object Object]" — which is what an
// unmapped UNIT3D extra (a list of next ranks) did. active_events is the one
// structured field Yata reads, and Fetch has just run normalizeActiveEvents on it.
func dropNested(data map[string]any) map[string]any {
	for k, v := range data {
		if k == activeEventsField {
			continue
		}
		switch v.(type) {
		case []any, map[string]any:
			delete(data, k)
		}
	}
	return data
}

// normalizeStrings applies the canonical-string cleanups to every fetcher's
// output. It runs HERE, after NormalizeAPIFields, because the cleanup is keyed
// by CANONICAL name and the field map has only just produced those — a def
// mapping joined_at → join_date still has the raw key inside its fetcher.
//
// join_date is what forced this. pathways parses it with a strict
// time.Parse("2006-01-02"), so an untrimmed "2026-08-21T03:58:59+00:00" fails
// and the account reads as brand new: every age requirement silently unmet,
// with no error anywhere. fetchCustom already normalised its own values (it
// resolves canonical names itself), so for that path this is a no-op — the
// cleanups are idempotent.
func normalizeStrings(data map[string]any) map[string]any {
	for k, v := range data {
		if str, ok := v.(string); ok {
			data[k] = normalizeCanonicalString(k, str)
		}
	}
	return data
}

// ── Unit3D ───────────────────────────────────────────────────────────────────

func (c *Client) fetchUnit3D(t models.Tracker) (map[string]any, *Error) {
	if strings.TrimSpace(t.APIKey) == "" {
		return nil, errf("no_key", nil)
	}
	base := strings.TrimRight(t.URL, "/")
	id := c.identify(t)
	data, ferr := c.getUnit3D(base+"/api/user", t.APIKey, id)
	if ferr != nil {
		return nil, ferr
	}
	// Counts → flags, before the rename: bool_fields keys are the API's OWN
	// field names, exactly as they are for a custom def. UNIT3D forks report
	// unread mail and notifications as COUNTS (Aither: "unread_pms": 0,
	// "unread_notifications": 1) where Yata's canonical fields are true/false
	// flags, so without this the envelope and bell never light.
	api := c.Registry.ResolveCustomAPI(t.URL, t.Type)
	if api != nil && len(api.BoolFields) > 0 {
		applyBoolFields(data, api.BoolFields)
	}
	// The def's own path mappings, read from the response as the API sent it
	// (before any rename), for values a fork nests where the flat
	// api_field_map can't reach: Nightbloom reports account age only inside
	// its class-progress objects. They fill gaps only, below.
	var mapped map[string]any
	if api != nil {
		mapped, _ = mapPaths(data, api)
	}
	// Rename fork field names to canonical ones FIRST. Everything below is
	// keyed on canonical names — convertCoreBytes converts "seed_size", not
	// whatever a fork happens to call it — so normalising afterwards (as
	// Fetch does for every kind) left a renamed field unconverted: Aither's
	// seeding_size reached the UI as the raw byte count 17001700882929
	// instead of 15.46 TiB. Fetch's own pass then finds nothing left to do.
	data = defs.NormalizeAPIFields(c.Registry.ResolveAPIFieldMap(t.URL, t.Type), data)
	// A value /api/user reports itself wins over a mapped one: the mapping
	// is there for what the top level lacks, not to second-guess it.
	for k, v := range mapped {
		if _, ok := data[k]; !ok {
			data[k] = v
		}
	}
	convertCoreBytes(data)
	// Site events from their own endpoint (opt-in per def), before the
	// normalisation below turns the list into the flat banner fields.
	// Best-effort: a promotion nobody can read is not worth failing a fetch
	// that otherwise succeeded.
	// JoinPath keeps the def's path on the tracker's host (API key).
	if ev := c.Registry.Events(t.URL, t.Type); ev != nil && ev.Path != "" {
		if evURL, jErr := netguard.JoinPath(base, ev.Path); jErr == nil {
			if evData, eErr := c.getUnit3D(evURL, t.APIKey, id); eErr == nil {
				mergeEventEndpoint(data, evData, *ev)
			}
		}
	}
	normalizeActiveEvents(data)
	// Supplementary extended-stats endpoint (opt-in per def). Newer UNIT3D
	// trackers expose formerly scrape-only stats (seed size, seed times, unread
	// flags, …) here, letting them turn scraping off entirely. Best-effort: a
	// failure here never fails the whole fetch — the core stats still return.
	if ext := c.Registry.ExtendedStats(t.URL, t.Type); ext != nil && ext.Path != "" {
		if extURL, jErr := netguard.JoinPath(base, ext.Path); jErr == nil {
			if extData, eErr := c.getUnit3D(extURL, t.APIKey, id); eErr == nil {
				mergeExtended(data, extData, ext.ByteFields)
			}
		}
	}
	return data, nil
}

// applyBoolFields turns counts (or any truthy value) into the "true"/"false"
// flag strings Yata's boolean stat fields carry, in place. Same rule and same
// helper as a custom def's bool_fields — the mechanism existed only on that
// path, which is why a UNIT3D fork reporting an unread COUNT had no way to
// drive the flags.
func applyBoolFields(data map[string]any, boolFields map[string]string) {
	for jsonPath, canonical := range boolFields {
		v := nested(data, jsonPath)
		if v == nil {
			continue
		}
		// Drop the source field once converted, the way a field-map rename
		// does. Leaving it behind put a stray "Unread Pms: 0" row on the
		// detail page next to the flag derived from it.
		if jsonPath != canonical {
			delete(data, jsonPath)
		}
		data[canonical] = strconv.FormatBool(anyTruthy(v))
	}
}

// mergeEventEndpoint turns a site-events response into the structured
// active_events list normalizeActiveEvents already knows how to read, so an
// event fetched from its own endpoint renders exactly like one reported inline
// by /api/user. A response that is such a list already is taken as it is.
//
// Nothing is written when the event isn't running: an absent field means "no
// promotion", which is what the UI shows when it has never seen one. A stock
// active_events list from /api/user always wins, being the richer source.
func mergeEventEndpoint(data map[string]any, ev map[string]any, spec defs.EventsSpec) {
	if _, already := data[activeEventsField]; already {
		return
	}
	if spec.ListField != "" {
		if list, ok := nested(ev, spec.ListField).([]any); ok && len(list) > 0 {
			data[activeEventsField] = list
		}
		return
	}
	if !anyTruthy(nested(ev, spec.ActiveField)) {
		return
	}
	event := map[string]any{"name": spec.EventLabel(), "status": "live"}
	if spec.UntilField != "" {
		if until := eventUnix(nested(ev, spec.UntilField)); until > 0 {
			event["ends_at"] = until
		}
	}
	data[activeEventsField] = []any{event}
}

// getUnit3D fetches a UNIT3D JSON endpoint using Bearer auth, which keeps the
// API token out of the request URL — and therefore out of the tracker's access
// logs and any intermediary proxy/CDN. If a tracker rejects the header (401/403,
// e.g. an older UNIT3D instance), it transparently falls back to the classic
// ?api_token= query form so no setup can regress. Every current UNIT3D tracker
// we've probed accepts Bearer, so the fallback effectively never fires.
func (c *Client) getUnit3D(url, key, identify string) (map[string]any, *Error) {
	data, ferr := c.getJSON(url, map[string]string{"Authorization": "Bearer " + key}, identify)
	if ferr != nil && (ferr.Kind == "http_401" || ferr.Kind == "http_403") {
		data, ferr = c.getJSON(url+"?api_token="+key, nil, identify)
	}
	if ferr != nil {
		return nil, ferr
	}
	data = unwrapUnit3DEnvelope(data)
	// Both here, not in fetchUnit3D: mergeExtended copies every key the core
	// response doesn't already have, so an api_key object on the EXTENDED
	// endpoint would be merged into the stats and persisted. Sanitising only the
	// core response made that strictly more likely, because deleting the core
	// copy removes the overlap that would otherwise have blocked the merge.
	extractAPIKeyExpiry(data)
	return data, nil
}

// unit3dEnvelopeMarkers are field names used to recognise an envelope.
// Requiring one of them inside "data" means a response that happens to carry an
// unrelated top-level "data" object is left alone.
//
// It covers BOTH endpoints getUnit3D serves. A tracker that wraps /api/user
// almost certainly wraps its extended-stats endpoint too — it is a site-wide
// API convention, not a per-endpoint one — and an extended response carries
// supplementary fields (seed_size, avg_seed_time, …) rather than the core ones.
// With core-only markers its envelope would go unrecognised, and mergeExtended
// would then copy the literal "data" map into the stats as a field: every
// extended stat lost, and a nested object persisted to the stat layer.
//
// Raw names, since this runs before NormalizeAPIFields — hence seedbonus
// alongside bonus_points.
var unit3dEnvelopeMarkers = []string{
	// core /api/user
	"username", "group", "uploaded", "downloaded", "ratio", "buffer",
	"seeding", "leeching", "seedbonus", "bonus_points", "hit_and_runs",
	// extended stats (ExtendedStatsSpec)
	"seed_size", "avg_seed_time", "real_uploaded", "real_downloaded",
	"real_ratio", "fl_tokens", "unread_mail",
}

// unwrapUnit3DEnvelope flattens the {"data": {...}, "api_key": {...}} shape LST
// moved to in 2026-08 back into the flat map the rest of the pipeline expects.
//
// This matters more than it looks. NormalizeAPIFields, convertCoreBytes and
// every def's api_field_map look fields up at the TOP level, so an envelope
// makes all of them miss: the request succeeds, parses, and yields a tracker
// reporting nothing at all. There is no error to notice — which is exactly how
// LST went quiet.
//
// Unwrapping in getUnit3D covers /api/user and the extended-stats endpoint from
// one place, and leaves every downstream step and every existing def untouched.
//
// Siblings of "data" are kept so metadata outside the envelope (api_key today,
// whatever follows later) stays reachable. Inner keys win a collision: the
// envelope holds the stats, the outer level describes the request.
func unwrapUnit3DEnvelope(raw map[string]any) map[string]any {
	inner, ok := raw["data"].(map[string]any)
	if !ok {
		return raw
	}
	marked := false
	for _, m := range unit3dEnvelopeMarkers {
		if _, found := inner[m]; found {
			marked = true
			break
		}
	}
	if !marked {
		return raw
	}
	out := make(map[string]any, len(inner)+len(raw))
	for k, v := range inner {
		out[k] = v
	}
	for k, v := range raw {
		if k == "data" {
			continue
		}
		if _, exists := out[k]; !exists {
			out[k] = v
		}
	}
	return out
}

// APIKeyExpiryField carries the expiry of an expiring API token, for trackers
// that issue them (LST, 2026-08). The tracker's own RFC3339 string is kept
// as-is; turning it into "expires in N days" is a presentation decision and
// belongs above the fetcher, not here.
const APIKeyExpiryField = "api_key_expires_at"

// extractAPIKeyExpiry promotes api_key.expires_at to a canonical top-level
// field and removes the nested object.
//
// The removal is deliberate, not tidiness: whatever remains in this map is
// persisted to the API stat layer and its history. Today the object holds only
// an expiry, but it is the tracker's description of the CREDENTIAL, and a
// future field there could put the token itself into stored stats. Dropping it
// at the boundary means that can never happen by accident.
func extractAPIKeyExpiry(data map[string]any) {
	meta, ok := data["api_key"].(map[string]any)
	if !ok {
		return
	}
	if s, ok := meta["expires_at"].(string); ok && strings.TrimSpace(s) != "" {
		data[APIKeyExpiryField] = s
	}
	delete(data, "api_key")
}

// coreByteFields are the /api/user values that carry byte counts. Everything
// else UNIT3D returns is already a count, a ratio or a display string.
//
// The last three come with UNIT3D's expanded user stats, which serve them from
// /api/user rather than a supplementary endpoint. Only numbers are converted,
// so a tracker that doesn't send one, or sends it formatted, is untouched.
var coreByteFields = []string{
	"uploaded", "downloaded", "buffer",
	"seed_size", "real_uploaded", "real_downloaded",
}

// convertCoreBytes turns raw byte counts from /api/user into size strings.
//
// Two response shapes exist in the wild, and the Go type tells them apart:
// a stock UNIT3D install returns these fields as JSON NUMBERS of bytes, while
// some forks (ReelFliX, Upload.cx) pre-format them as "620.01 GiB" STRINGS.
// Only numbers are converted, so a fork's strings pass through untouched and
// nothing can be converted twice. Without this, a stock install's byte counts
// reached the UI as bare numbers and were read as though they were already
// GiB — the extended-stats path (mergeExtended) converts its own byte fields,
// but core values are authoritative there and so were never touched.
//
// The residual assumption is that a NUMBER always means bytes. No known fork
// returns a number in any other unit; one that did would be misread by a
// factor of ~1e9, so it would be obvious rather than subtly wrong.
//
// Negative buffers (downloaded above uploaded) fall out as "0.00 B" from
// BytesToSize, matching what the custom fetcher's buffer_from_bytes already
// does — worth keeping identical, not "fixing" here.
func convertCoreBytes(data map[string]any) {
	for _, f := range coreByteFields {
		if n, ok := data[f].(float64); ok {
			data[f] = parse.BytesToSize(int64(n))
		}
	}
}

// ── Active events ────────────────────────────────────────────────────────────

// activeEventsField is the structured event list newer UNIT3D installs return
// from /api/user: one object per running promotion, covering both global states
// (site-wide freeleech) and rows from the events table (upload contests), each
// with a name, status, window, and sometimes a URL, prize table and the user's
// own progress.
//
// Yata's canonical event fields predate it and are deliberately flat — a single
// banner string plus one countdown target — because that is all a grid card or
// a table row has room for, and alert rules are written against them. Rather
// than replace them, normalizeActiveEvents DERIVES them from the list and keeps
// the list itself, so every existing surface keeps working while the detail
// page can show the full picture.
const activeEventsField = "active_events"

// normalizeActiveEvents fills active_event / active_event_ends_at from the
// structured list, and rewrites the list into a form the frontend can render
// without date parsing.
//
// Only LIVE events feed the banner and the countdown: an event that hasn't
// started yet is real and worth listing, but announcing it as though freeleech
// were running right now would be wrong. Timestamps become unix seconds (the
// countdown ticker's unit) and null fields are dropped, so the UI can test for
// presence instead of null-checking every key. Everything else passes through
// untouched — a tracker adding a field to these objects tomorrow should reach
// the UI without a Yata release.
func normalizeActiveEvents(data map[string]any) {
	v, present := data[activeEventsField]
	if !present {
		return
	}
	raw, ok := v.([]any)
	if !ok {
		// An object, string or null is not a list of events: dropped here,
		// never stored for the page to make sense of.
		delete(data, activeEventsField)
		return
	}
	events := make([]any, 0, len(raw))
	var names []string
	var soonestEnd int64
	staleBefore := now().Add(-eventGrace).Unix()
	for _, item := range raw {
		ev, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if len(events) >= maxActiveEvents {
			break
		}
		clean := make(map[string]any, len(ev))
		for k, v := range ev {
			if v == nil {
				continue
			}
			// The fields the UI prints as text must be text: a number or an
			// object there is not a name, and would only break rendering.
			if eventTextFields[k] {
				if _, ok := v.(string); !ok {
					continue
				}
			}
			clean[k] = v
		}
		endsAt := eventUnix(clean["ends_at"])
		if endsAt > 0 && endsAt < staleBefore {
			// Some trackers never take the flag down: Aither's events endpoint
			// kept answering "freeleech is on, until the 5th" ten days after
			// the 5th. An event that far gone is not information, so it is
			// dropped here rather than shown as "Ended" indefinitely.
			continue
		}
		// A time that doesn't parse is dropped, never passed through: the UI
		// only ever receives unix seconds here, and a tracker's raw string in
		// their place would reach the page as markup.
		if endsAt > 0 {
			clean["ends_at"] = endsAt
		} else {
			delete(clean, "ends_at")
		}
		if startsAt := eventUnix(clean["starts_at"]); startsAt > 0 {
			clean["starts_at"] = startsAt
		} else {
			delete(clean, "starts_at")
		}
		// The display label, derived once here rather than re-derived by every
		// consumer. The flat active_event banner already used eventName; the
		// Detail page renders the STRUCTURED list instead and was reading
		// name-or-type directly, so PeerGarden's {type:"movie_club",
		// title:"Dark City"} showed as the raw slug "movie_club" — it never
		// looked at "title" at all. One field means one naming rule.
		if label := eventName(clean); label != "" {
			clean["label"] = label
		}
		events = append(events, clean)

		status, _ := clean["status"].(string)
		if status != "" && !strings.EqualFold(status, "live") {
			continue
		}
		if name := eventName(clean); name != "" {
			names = append(names, name)
		}
		if endsAt > 0 && (soonestEnd == 0 || endsAt < soonestEnd) {
			soonestEnd = endsAt
		}
	}
	if len(events) == 0 {
		// An empty list means "no events", not "unknown" — leaving the key in
		// would store an empty array that reads as a field the tracker reports.
		delete(data, activeEventsField)
		return
	}
	data[activeEventsField] = events
	if len(names) > 0 {
		data["active_event"] = strings.Join(names, " · ")
	}
	if soonestEnd > 0 {
		// The SOONEST end, so the countdown always names the next thing to
		// expire rather than an outer window that is still weeks away.
		data["active_event_ends_at"] = soonestEnd
	}
}

// maxActiveEvents caps the list kept from one response; a tracker running more
// promotions than this at once is sending something other than promotions.
const maxActiveEvents = 50

// eventTextFields are the event keys the UI shows as text. Anything else in an
// event passes through untouched.
var eventTextFields = map[string]bool{
	"type": true, "name": true, "title": true, "label": true,
	"description": true, "icon": true, "status": true, "url": true,
}

// eventGrace is how long a finished event is still listed (as "Ended") before
// it is dropped. Long enough that an event ending overnight is still visible
// the next day, and that a tracker whose clock runs a little behind Yata's
// never loses a live one.
const eventGrace = 48 * time.Hour

// now is the clock normalizeActiveEvents reads; tests pin it.
var now = time.Now

// eventName is an event's display name, falling back to a prettified type slug
// ("upload_contest" → "Upload Contest") when the tracker leaves name null.
func eventName(ev map[string]any) string {
	kind := prettyEventType(ev)
	// "name", then "title" — the other spelling in the wild. Both carry the
	// specific name of a themed event where "type" only has the generic slug.
	own, _ := ev["name"].(string)
	if strings.TrimSpace(own) == "" {
		own, _ = ev["title"].(string)
	}
	own = strings.TrimSpace(own)
	if own == "" {
		return kind // nothing specific to say; the type IS the name
	}
	if kind == "" || eventTypeIsRedundant(kind, own) {
		return own
	}
	// The type adds information the name doesn't carry. PeerGarden's movie
	// club is the case that forced this: its events arrive as
	// {"type":"movie_club","title":"Dark City"}, so the banner read simply
	// "Dark City" — a film title with a countdown and no hint of what it was.
	return kind + " — " + own
}

// prettyEventType turns an event's slug into words: "movie_club" → "Movie
// Club". Empty when the event carries no type.
func prettyEventType(ev map[string]any) string {
	slug, _ := ev["type"].(string)
	if slug = strings.TrimSpace(slug); slug == "" {
		return ""
	}
	parts := strings.Split(strings.ReplaceAll(slug, "-", "_"), "_")
	for i, p := range parts {
		if p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

// eventTypeIsRedundant reports whether an event's own name already says what
// its type says, so prefixing would only repeat it.
//
// Separators are stripped before comparing, because the two spell the same
// thing differently: a "global-free-leech" event titled "Global Freeleech
// Weekend!" is the same words, and a naive substring test would miss that and
// render "Global Free Leech — Global Freeleech Weekend!". Punctuation goes too,
// so a trailing "!" can't defeat the check.
//
// But stripping alone matches too eagerly, because a short type can be the
// opening of a longer word: "contest" sits inside "Contestant of the Month",
// which is a different thing entirely and does deserve its prefix. So the match
// must also END where a word ended in the original text. Only the end is
// checked, not the start — a type appearing as the tail of a compound ("leech"
// within "Freeleech") genuinely is restated by the name.
func eventTypeIsRedundant(kind, own string) bool {
	k, _ := squashWords(kind)
	if k == "" {
		return true // nothing to prefix with
	}
	o, wordEnds := squashWords(own)
	for i := 0; i+len(k) <= len(o); i++ {
		if o[i:i+len(k)] == k && wordEnds[i+len(k)-1] {
			return true
		}
	}
	return false
}

// squashWords reduces a label to its letters and digits, and reports for each
// surviving character whether a word ended there in the original.
func squashWords(s string) (string, []bool) {
	var b strings.Builder
	var wordEnds []bool
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			wordEnds = append(wordEnds, false)
			continue
		}
		if n := len(wordEnds); n > 0 {
			wordEnds[n-1] = true // a separator closes the word before it
		}
	}
	if n := len(wordEnds); n > 0 {
		wordEnds[n-1] = true // so does the end of the string
	}
	return b.String(), wordEnds
}

// eventUnix reads an event timestamp as unix seconds. Accepts the RFC3339 the
// UNIT3D schema uses ("2026-08-01T00:00:00+00:00") and a bare number, so a fork
// serialising these as epoch seconds needs no special case. 0 = unusable.
func eventUnix(v any) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	// int64/int arrive from Go code rather than from decoded JSON — the events
	// endpoint hands its already-parsed end time straight to this list.
	case int64:
		return t
	case int:
		return int64(t)
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return 0
		}
		for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
			if parsed, err := time.Parse(layout, s); err == nil {
				return parsed.Unix()
			}
		}
		// US-style with a named zone — what UNIT3D's events endpoint returns
		// ("09/05/2026 1:00 AM EST").
		for _, layout := range []string{"01/02/2006 3:04 PM MST", "01/02/2006 15:04 MST",
			"01/02/2006 3:04 PM", "01/02/2006 15:04"} {
			if parsed, err := time.Parse(layout, s); err == nil {
				return applyNamedZone(parsed, s).Unix()
			}
		}
	}
	return 0
}

// namedZoneOffsets maps the zone abbreviations these responses actually use to
// their UTC offset in hours.
//
// This exists because time.Parse does something surprising with an
// abbreviation it can't resolve: rather than failing, it fabricates a zone with
// that name and an offset of ZERO. "1:00 AM EST" therefore parses to 01:00 UTC
// — five hours adrift — and every countdown built from it is wrong by exactly
// the offset, with nothing to show for it in a log.
//
// Only unambiguous abbreviations are listed. CST is deliberately absent: it is
// US Central and China Standard, six hours and thirteen zones apart, and
// guessing wrong is worse than declining to guess.
var namedZoneOffsets = map[string]int{
	"UTC": 0, "GMT": 0, "Z": 0,
	"EST": -5, "EDT": -4, "CDT": -5, "MST": -7, "MDT": -6, "PST": -8, "PDT": -7,
	"AKST": -9, "AKDT": -8, "HST": -10,
	"BST": 1, "CET": 1, "CEST": 2, "EET": 2, "EEST": 3,
	"AEST": 10, "AEDT": 11, "NZST": 12, "NZDT": 13,
}

// applyNamedZone repairs a time whose zone abbreviation time.Parse could not
// resolve, using the trailing abbreviation in the original string. A time that
// already carries a real offset, or whose abbreviation isn't one we can place,
// is returned untouched — reading it as UTC is the same assumption the rest of
// this file makes for a bare timestamp.
func applyNamedZone(parsed time.Time, raw string) time.Time {
	name, offset := parsed.Zone()
	if offset != 0 || name == "" || name == "UTC" {
		return parsed
	}
	hours, ok := namedZoneOffsets[strings.ToUpper(name)]
	if !ok {
		return parsed
	}
	return parsed.Add(time.Duration(-hours) * time.Hour)
}

// apiErrorMessage interprets a custom API's top-level "error" field. It
// reports whether the response is genuinely an error and, if so, the best
// message available.
//
// Only a TRUTHY value counts: a string with content, a non-empty error object,
// or boolean true. Empty strings, false, null, 0 and a missing field are all
// "no error" — the shapes APIs use when they include the field unconditionally.
func apiErrorMessage(v any) (string, bool) {
	const fallback = "API error"
	switch value := v.(type) {
	case nil:
		return "", false
	case string:
		if strings.TrimSpace(value) == "" {
			return "", false
		}
		return value, true
	case bool:
		return fallback, value
	case float64:
		return fallback, value != 0
	case map[string]any:
		if len(value) == 0 {
			return "", false
		}
		if text, ok := value["message"].(string); ok && strings.TrimSpace(text) != "" {
			return text, true
		}
		return fallback, true
	case []any:
		return fallback, len(value) > 0
	}
	return fallback, true // unknown non-nil shape — safer to surface it
}

// trackerMessage is text a tracker sent about a failure, trimmed and with
// the tracker's own credentials masked, URL-escaped or not. It goes to the log
// and the UI, and a message that quotes the key back ("invalid key …") would
// carry it there; redact.Error masks only URLs.
func trackerMessage(msg string, t models.Tracker) string {
	msg = strings.TrimSpace(msg)
	for _, secret := range []string{t.APIKey, t.SessionCookie} {
		s := strings.TrimSpace(secret)
		if s == "" {
			continue
		}
		msg = strings.ReplaceAll(msg, s, "[redacted]")
		// Servers refuse longer headers, and a long pattern is slow to build.
		if len(s) <= 16<<10 {
			msg = credentialPattern(s).ReplaceAllLiteralString(msg, "[redacted]")
		}
	}
	return msg
}

// credentialPattern matches a credential with any of its characters
// URL-escaped. Escapers differ in which ones they escape, and in the case of
// the hex, so no one escaped form is enough.
func credentialPattern(secret string) *regexp.Regexp {
	var b strings.Builder
	for _, r := range secret {
		c := string(r)
		fmt.Fprintf(&b, "(?:%s|(?i:", regexp.QuoteMeta(c))
		for _, x := range []byte(c) {
			fmt.Fprintf(&b, "%%%02X", x)
		}
		b.WriteString(")")
		if r == ' ' {
			b.WriteString(`|\+`)
		}
		b.WriteString(")")
	}
	return regexp.MustCompile(b.String())
}

// mergeExtended folds an extended-stats response into the core /api/user map.
// Core values are authoritative (never overwritten — e.g. username appears in
// both); fields named in byteFields are converted from raw bytes to size
// strings; everything else (seconds, counts, ratios, bools) passes through.
func mergeExtended(core, ext map[string]any, byteFields []string) {
	isByte := make(map[string]bool, len(byteFields))
	for _, f := range byteFields {
		isByte[f] = true
	}
	for k, v := range ext {
		if _, exists := core[k]; exists {
			continue // core /api/user wins on any overlap
		}
		switch {
		case isByte[k]:
			core[k] = parse.BytesToSize(int64(parse.AnyFloat(v)))
		default:
			if b, ok := v.(bool); ok {
				// Present booleans (e.g. unread_mail) as the "true"/"false"
				// strings the scrape presence-flag path already produces, so the
				// UI's unread-flag rows render identically whatever the source.
				core[k] = fmt.Sprintf("%t", b)
			} else {
				core[k] = v
			}
		}
	}
}

// identify resolves the def-level traffic-identification mode for a tracker
// ("ua" default / "header" / "none") — API requests identify themselves the
// same way scrapes do, so staff can monitor ALL of Yata's traffic.
func (c *Client) identify(t models.Tracker) string {
	return c.Registry.ResolveScrape(t.URL, t.Type).Identify
}

// Gazelle JSON is the ajax.php API used by Redacted-style Gazelle sites.
type gazelleJSONEnvelope struct {
	Status   string          `json:"status"`
	Response json.RawMessage `json:"response"`
	Error    string          `json:"error,omitempty"`
}

type gazelleJSONIndex struct {
	Username string `json:"username"`
	ID       int    `json:"id"`
	// nil on a fork that doesn't report them, which isn't a count of 0.
	GiftTokens  *float64 `json:"giftTokens"`
	MeritTokens *float64 `json:"meritTokens"`
}

type gazelleJSONUser struct {
	Username string `json:"username"`
	Stats    struct {
		JoinedDate string `json:"joinedDate"`
		Uploaded   int64  `json:"uploaded"`
		Downloaded int64  `json:"downloaded"`
		// Ratio and requiredRatio are numbers on Redacted and Orpheus, but some
		// forks send them as JSON strings ("38.17869") — accept either.
		Ratio         any    `json:"ratio"`
		Buffer        *int64 `json:"buffer"` // nil on a fork that doesn't report it
		RequiredRatio any    `json:"requiredRatio"`
	} `json:"stats"`
	Personal struct {
		Class   string `json:"class"`
		Warned  bool   `json:"warned"`
		Enabled bool   `json:"enabled"`
	} `json:"personal"`
	Community struct {
		Posts          int `json:"posts"`
		RequestsFilled int `json:"requestsFilled"`
		PerfectFLACs   int `json:"perfectFlacs"`
		Uploaded       int `json:"uploaded"`
		Groups         int `json:"groups"`
		Seeding        int `json:"seeding"`
		Leeching       int `json:"leeching"`
		Snatched       int `json:"snatched"`
		Invited        int `json:"invited"`
	} `json:"community"`
}

type gazelleJSONCommunityStats struct {
	Leeching    any `json:"leeching"`
	Seeding     any `json:"seeding"`
	Snatched    any `json:"snatched"`
	SeedingSize any `json:"seedingsize"`
}

func (c *Client) getGazelleJSON(t models.Tracker, url string, headers map[string]string, identify string, out any) *Error {
	body, ferr := c.getBody(url, headers, identify)
	if ferr != nil {
		return ferr
	}
	var env gazelleJSONEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		// The SHAPE of the response, never its contents. Diagnosing a parse
		// failure needs to know which keys arrived and what types they held;
		// the values are the account's own details (a Gazelle user endpoint
		// carries email, IRC key and inviter) and this text is logged.
		return errf("parse_error", fmt.Errorf("%w — body shape: %s", err, redact.JSONShape(body)))
	}
	if env.Status != "success" {
		message := env.Error
		if message == "" {
			message = "api_error"
		}
		return errf("api_error", fmt.Errorf("%s", trackerMessage(message, t)))
	}
	if err := json.Unmarshal(env.Response, out); err != nil {
		return errf("parse_error", err)
	}
	return nil
}

func (c *Client) fetchGazelleJSON(t models.Tracker) (map[string]any, *Error) {
	if strings.TrimSpace(t.APIKey) == "" {
		return nil, errf("no_key", nil)
	}
	identify := c.identify(t)
	headers := map[string]string{
		"Accept":        "application/json",
		"Authorization": strings.TrimSpace(t.APIKey),
	}
	base := strings.TrimRight(t.URL, "/") + "/ajax.php?action="

	// Every answer as sent, under its action, for the def's own mappings.
	answers := map[string]any{}
	get := func(action, params string, out any) *Error {
		var raw json.RawMessage
		if ferr := c.getGazelleJSON(t, base+action+params, headers, identify, &raw); ferr != nil {
			return ferr
		}
		var answer map[string]any
		if json.Unmarshal(raw, &answer) == nil {
			answers[action] = answer
		}
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return errf("parse_error", err)
		}
		return nil
	}

	var index gazelleJSONIndex
	if ferr := get("index", "", &index); ferr != nil {
		return nil, ferr
	}
	if index.ID <= 0 {
		return nil, errf("api_error", fmt.Errorf("index response missing user id"))
	}

	var user gazelleJSONUser
	if ferr := get("user", fmt.Sprintf("&id=%d", index.ID), &user); ferr != nil {
		return nil, ferr
	}
	// community_stats is supplementary (its only live use below is seed_size —
	// leeching/seeding/snatched already come from `user` above), and not every
	// Gazelle fork supports it (verified failing on Orpheus). A failure here
	// must not discard the index+user data that already succeeded. A def that
	// says its tracker has no seed size saves the request.
	var community gazelleJSONCommunityStats
	if td, ok := c.Registry.TrackerByURL(t.URL); !ok || td.Capabilities == nil ||
		!slices.Contains(td.Capabilities.APIStatsOmit, "seed_size") {
		_ = get("community_stats", fmt.Sprintf("&userid=%d", index.ID), &community)
	}

	joinDate := user.Stats.JoinedDate
	if len(joinDate) >= 10 {
		joinDate = joinDate[:10] // "2026-03-05 01:18:59" → date only
	}
	out := map[string]any{
		"username":         user.Username,
		"user_id":          fmt.Sprintf("%d", index.ID),
		"group":            user.Personal.Class,
		"uploaded":         parse.BytesToSize(user.Stats.Uploaded),
		"downloaded":       parse.BytesToSize(user.Stats.Downloaded),
		"buffer":           parse.BytesToSize(max(user.Stats.Uploaded-user.Stats.Downloaded, 0)),
		"ratio":            parse.AnyFloat(user.Stats.Ratio),
		"required_ratio":   parse.AnyFloat(user.Stats.RequiredRatio),
		"join_date":        joinDate,
		"warnings":         0,
		"seeding":          user.Community.Seeding,
		"leeching":         user.Community.Leeching,
		"snatched":         user.Community.Snatched,
		"users_invited":    user.Community.Invited,
		"uploads_approved": user.Community.Uploaded,
		"requests_filled":  user.Community.RequestsFilled,
		"forum_posts":      user.Community.Posts,
		"groups_uploaded":  user.Community.Groups,
		"perfect_flacs":    user.Community.PerfectFLACs,
	}
	if user.Stats.Buffer != nil {
		out["buffer"] = parse.BytesToSize(*user.Stats.Buffer)
	}
	// Nothing downloaded yet: forks answer 0 or -1, which would read as the
	// worst ratio there is.
	if user.Stats.Downloaded == 0 {
		delete(out, "ratio")
		if user.Stats.Uploaded > 0 {
			out["ratio"] = "Infinity"
		}
	}
	if index.GiftTokens != nil || index.MeritTokens != nil {
		tokens := 0.0
		for _, n := range []*float64{index.GiftTokens, index.MeritTokens} {
			if n != nil {
				tokens += *n
			}
		}
		out["fl_tokens"] = tokens
	}
	if user.Personal.Warned {
		out["warnings"] = 1
	}
	if size, ok := community.SeedingSize.(string); ok && strings.TrimSpace(size) != "" {
		out["seed_size"] = size
	}

	// The def's own mappings, over every answer. They fill gaps only, as on a
	// UNIT3D tracker.
	if api := c.Registry.ResolveCustomAPI(t.URL, t.Type); api != nil {
		for _, action := range api.AjaxActions {
			_ = get(action, "", nil)
		}
		mapped, _ := mapPaths(answers, api)
		for jsonPath, canonical := range api.BoolFields {
			if v := nested(answers, jsonPath); v != nil {
				mapped[canonical] = strconv.FormatBool(anyTruthy(v))
			}
		}
		for k, v := range mapped {
			if _, ok := out[k]; !ok {
				out[k] = v
			}
		}
	}
	return out, nil
}

// GazelleGames exposes its own Gazelle-derived API at api.php. The filename
// matches the fetchGazelle (Anthelion) endpoint and the envelope matches
// ajax.php, but that is where the resemblance stops: different query grammar,
// different response shapes, and the stats need three chained calls. Hence a
// third fetcher rather than a branch inside either of the others.
type gazelleGamesQuickUser struct {
	Username  string `json:"username"`
	ID        int    `json:"id"`
	UserStats struct {
		Class string `json:"class"`
	} `json:"userstats"`
}

type gazelleGamesRatio struct {
	Uploaded      any `json:"uploaded"`
	Downloaded    any `json:"downloaded"`
	Ratio         any `json:"ratio"`
	Buffer        any `json:"buffer"`
	Disposable    any `json:"disposable"`
	RequiredRatio any `json:"reqratio"`
}

type gazelleGamesUser struct {
	Stats struct {
		JoinedDate string  `json:"joinedDate"`
		ShareScore float64 `json:"shareScore"`
		Gold       float64 `json:"gold"`
	} `json:"stats"`
	Personal struct {
		HNRs    *int `json:"hnrs"`
		Warned  bool `json:"warned"`
		Invites *int `json:"invites"`
	} `json:"personal"`
	Community struct {
		HourlyGold     *float64 `json:"hourlyGold"`
		ActualPosts    *int     `json:"actualPosts"`
		IRCActualLines *int     `json:"ircActualLines"`
		Seeding        *int     `json:"seeding"`
		Leeching       *int     `json:"leeching"`
		Snatched       *int     `json:"snatched"`
		UniqueSnatched *int     `json:"uniqueSnatched"`
		SeedSize       *int64   `json:"seedSize"`
	} `json:"community"`
	Achievements struct {
		NextLevel       string `json:"nextLevel"`
		TotalPoints     int    `json:"totalPoints"`
		PointsToNextLvl int    `json:"pointsToNextLvl"`
	} `json:"achievements"`
}

func (c *Client) fetchGazelleGames(t models.Tracker) (map[string]any, *Error) {
	key := strings.TrimSpace(t.APIKey)
	if key == "" {
		return nil, errf("no_key", nil)
	}
	base := strings.TrimRight(t.URL, "/") + "/api.php?request="
	identify := c.identify(t)
	headers := map[string]string{"Accept": "application/json", "X-API-Key": key}

	var quick gazelleGamesQuickUser
	if ferr := c.getGazelleJSON(t, base+"quick_user", headers, identify, &quick); ferr != nil {
		return nil, ferr
	}
	if quick.ID <= 0 {
		return nil, errf("api_error", fmt.Errorf("quick_user response missing user id"))
	}
	var ratio gazelleGamesRatio
	if ferr := c.getGazelleJSON(t, base+"user_stats_ratio", headers, identify, &ratio); ferr != nil {
		return nil, ferr
	}
	// user is supplementary (join date, gold/share score, achievements,
	// HNRs/invites) — the core uploaded/downloaded/ratio/buffer numbers above
	// already succeeded, so a failure here must not discard them.
	var user gazelleGamesUser
	_ = c.getGazelleJSON(t, fmt.Sprintf("%suser&id=%d", base, quick.ID), headers, identify, &user)

	joinDate := user.Stats.JoinedDate
	if len(joinDate) >= 10 {
		joinDate = joinDate[:10]
	}
	out := map[string]any{
		"username":             quick.Username,
		"user_id":              fmt.Sprintf("%d", quick.ID),
		"group":                quick.UserStats.Class,
		"uploaded":             parse.BytesToSize(int64(parse.AnyFloat(ratio.Uploaded))),
		"downloaded":           parse.BytesToSize(int64(parse.AnyFloat(ratio.Downloaded))),
		"buffer":               parse.BytesToSize(int64(parse.AnyFloat(ratio.Buffer))),
		"disposable":           parse.BytesToSize(int64(parse.AnyFloat(ratio.Disposable))),
		"ratio":                parse.AnyFloat(ratio.Ratio),
		"required_ratio":       parse.AnyFloat(ratio.RequiredRatio),
		"join_date":            joinDate,
		"bonus_points":         user.Stats.Gold,
		"share_score":          user.Stats.ShareScore,
		"warnings":             0,
		"achievement_points":   user.Achievements.TotalPoints,
		"points_to_next_level": user.Achievements.PointsToNextLvl,
		"next_group":           user.Achievements.NextLevel,
	}
	if user.Personal.Warned {
		out["warnings"] = 1
	}
	if user.Personal.HNRs != nil {
		out["hit_and_runs"] = *user.Personal.HNRs
	}
	if user.Personal.Invites != nil {
		out["invites"] = *user.Personal.Invites
	}
	if user.Community.HourlyGold != nil {
		out["hourly_gold"] = *user.Community.HourlyGold
	}
	if user.Community.ActualPosts != nil {
		out["forum_posts"] = *user.Community.ActualPosts
	}
	if user.Community.IRCActualLines != nil {
		out["irc_lines"] = *user.Community.IRCActualLines
	}
	if user.Community.Seeding != nil {
		out["seeding"] = *user.Community.Seeding
	}
	if user.Community.Leeching != nil {
		out["leeching"] = *user.Community.Leeching
	}
	if user.Community.Snatched != nil {
		out["snatched"] = *user.Community.Snatched
	}
	if user.Community.UniqueSnatched != nil {
		out["unique_snatched"] = *user.Community.UniqueSnatched
	}
	if user.Community.SeedSize != nil {
		out["seed_size"] = parse.BytesToSize(*user.Community.SeedSize)
	}
	return out, nil
}

// ── Custom (fully data-driven) ───────────────────────────────────────────────

func (c *Client) fetchCustom(t models.Tracker) (map[string]any, *Error) {
	// The description may come from the tracker def, from its type (a family
	// sharing one endpoint), or from both merged together.
	api := c.Registry.ResolveCustomAPI(t.URL, t.Type)
	if api == nil || api.Path == "" {
		return nil, errf("no_def", fmt.Errorf("no custom API def for %s", t.URL))
	}
	path := api.Path
	if strings.Contains(path, "{username}") {
		if strings.TrimSpace(t.Username) == "" {
			return nil, errf("no_username", nil)
		}
		path = strings.ReplaceAll(path, "{username}", url.QueryEscape(strings.TrimSpace(t.Username)))
	}
	method := http.MethodGet
	if api.Method == http.MethodPost {
		method = http.MethodPost
	}
	var requestBody io.Reader
	if api.AuthMethod == "api_key_json_rpc" {
		if strings.TrimSpace(t.APIKey) == "" {
			return nil, errf("no_key", nil)
		}
		if strings.TrimSpace(api.JSONRPCMethod) == "" {
			return nil, errf("request_error", fmt.Errorf("missing JSON-RPC method"))
		}
		payload, marshalErr := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"method":  api.JSONRPCMethod,
			"params":  []string{t.APIKey},
			"id":      1,
		})
		if marshalErr != nil {
			return nil, errf("request_error", marshalErr)
		}
		method = http.MethodPost
		requestBody = bytes.NewReader(payload)
	}
	// Which client is used follows where the ADDRESS came from, not what is
	// being fetched: a def-chosen destination is held to DefBaseURLPolicy.
	// Enforcement is at connect time, in the dialer, so a hostname that
	// resolves inward is caught as well as a literal private address.
	baseURL, client := t.URL, c.HTTP
	if strings.TrimSpace(api.BaseURL) != "" {
		baseURL, client = api.BaseURL, c.defBaseClient()
	}
	reqURL, err := netguard.JoinPath(baseURL, path)
	if err != nil {
		return nil, errf("blocked_destination", err)
	}
	req, err := http.NewRequest(method, reqURL, requestBody)
	if err != nil {
		return nil, errf("request_error", err)
	}
	req.Header.Set("Accept", "application/json")
	if api.AuthMethod == "api_key_json_rpc" {
		req.Header.Set("Content-Type", "application/json")
	}
	ident.Apply(req, c.identify(t))

	if aErr := applyCustomAuth(req, api, t); aErr != nil {
		return nil, aErr
	}

	resp, err := client.Do(req)
	if err != nil {
		if netguard.IsBlocked(err) {
			// A def naming a destination Yata refuses is a def bug, not a
			// network failure, and reads very differently in the UI.
			return nil, errf("blocked_destination", err)
		}
		return nil, errf(classifyNetErr(err), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errf(fmt.Sprintf("http_%d", resp.StatusCode), fmt.Errorf("http %d", resp.StatusCode))
	}
	body, err := netguard.ReadLimited(resp.Body, netguard.MaxResponseBytes)
	if err != nil {
		return nil, errf("read_error", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, errf("parse_error", err)
	}
	// The tracker's own words, where the def says where to find them, say
	// what a generic message can't: an expired key reads as one.
	own := ""
	if api.ErrorMessageField != "" {
		if msg, ok := nested(raw, api.ErrorMessageField).(string); ok {
			own = trackerMessage(msg, t)
		}
	}
	// An "error" key only means failure when it actually carries one. Plenty
	// of APIs include the field on EVERY response and leave it empty on
	// success ("", false, null, 0), so treating its mere presence as a failure
	// would reject perfectly good payloads — with a useless "API error" at
	// that, since there is no message to report.
	if msg, failed := apiErrorMessage(raw["error"]); failed {
		if own != "" {
			msg = own
		}
		return nil, errf("api_error", fmt.Errorf("%s", trackerMessage(msg, t)))
	}
	if api.SuccessField != "" && fmt.Sprint(nested(raw, api.SuccessField)) != api.SuccessValue {
		if own != "" {
			return nil, errf("api_error", fmt.Errorf("%s", own))
		}
		return nil, errf("api_error", fmt.Errorf("unexpected %s value", api.SuccessField))
	}

	out, rawBytes := mapPaths(raw, api)

	// Both fill a gap only: the tracker's own buffer and ratio win. Both need
	// both counts: a missing download count isn't a download of nothing, which
	// would make the ratio ∞ and the buffer the whole upload.
	up, haveUp := rawBytes["uploaded"]
	down, haveDown := rawBytes["downloaded"]
	haveBoth := haveUp && haveDown

	if api.BufferFromBytes && haveBoth {
		if _, reported := out["buffer"]; !reported {
			out["buffer"] = parse.BytesToSize(max(up-down, 0))
		}
	}

	if api.RatioFromBytes && haveBoth {
		if _, mapped := out["ratio"]; !mapped {
			switch {
			case down > 0:
				out["ratio"] = float64(up) / float64(down)
			case up > 0:
				out["ratio"] = "Infinity" // nothing downloaded yet → ∞
			}
			// both zero: no ratio row — a 0/0 account has no meaningful ratio
		}
	}

	// Bool flags: a truthy value (a non-zero count, JSON true, or a non-empty
	// string) → "true". Lets an unread-COUNT drive the unread_mail flag.
	for jsonPath, canonical := range api.BoolFields {
		if v := nested(raw, jsonPath); v != nil {
			out[canonical] = strconv.FormatBool(anyTruthy(v))
		}
	}

	// Structured event list → the canonical active_events, and from there the
	// flat banner + countdown fields, through the same normaliser the UNIT3D
	// path uses. The field map handles only scalars, so a list needs this step.
	if api.EventList != "" {
		if list, ok := nested(raw, api.EventList).([]any); ok && len(list) > 0 {
			out[activeEventsField] = list
			normalizeActiveEvents(out)
		}
	}

	// A part as a whole-number percent of its whole, rounded down so a rank's
	// threshold on it is never met early.
	for canonical, paths := range api.PercentFields {
		if len(paths) != 2 {
			continue
		}
		part, whole := nested(raw, paths[0]), nested(raw, paths[1])
		if part == nil || whole == nil {
			continue
		}
		if pct, ok := percentOf(parse.AnyFloat(part), parse.AnyFloat(whole)); ok {
			out[canonical] = pct
		}
	}

	// Membership class id/name → a group NAME from the def's groups. Some APIs
	// report the rank as a numeric class ("class": 3) rather than its name,
	// or in parts (a tier and a level).
	if len(api.ClassMap) > 0 {
		if key, ok := classLookupKey(raw, api); ok {
			if name, ok := api.ClassMap[key]; ok {
				out["group"] = name
			}
		}
	}
	return out, nil
}

// percentOf is part as a whole-number percent of whole, rounded down, or
// false for a whole that isn't positive. It works on the numbers' shortest
// decimal forms, as the API most likely sent them: 0.29 of 1 is 29, where
// 0.29 × 100 in floating point is 28.999… and would floor to 28.
func percentOf(part, whole float64) (int, bool) {
	p, okP := new(big.Rat).SetString(strconv.FormatFloat(part, 'g', -1, 64))
	w, okW := new(big.Rat).SetString(strconv.FormatFloat(whole, 'g', -1, 64))
	if !okP || !okW || w.Sign() <= 0 {
		return 0, false
	}
	q := new(big.Rat).Quo(new(big.Rat).Mul(p, big.NewRat(100, 1)), w)
	// A Rat's denominator is positive, so Div (Euclidean) is the floor.
	n := new(big.Int).Div(q.Num(), q.Denom())
	if !n.IsInt64() {
		return 0, false
	}
	return int(n.Int64()), true
}

// classLookupKey is the ClassMap key for a response: class_fields' values
// joined by a space ("bronze", 1 → "bronze 1"), all of them present, or else
// class_field's value.
func classLookupKey(raw map[string]any, api *defs.CustomAPI) (string, bool) {
	if len(api.ClassFields) > 0 {
		parts := make([]string, 0, len(api.ClassFields))
		for _, p := range api.ClassFields {
			v := nested(raw, p)
			if v == nil {
				return "", false
			}
			parts = append(parts, classKey(v))
		}
		return strings.Join(parts, " "), true
	}
	if api.ClassField != "" {
		if v := nested(raw, api.ClassField); v != nil {
			return classKey(v), true
		}
	}
	return "", false
}

// mapPaths reads a def's path mappings out of a JSON response: field_map,
// sum_fields, unix_fields, age_fields, byte_fields and sum_bytes_fields, in
// that order, a later kind overwriting an earlier one. It returns the mapped
// values plus the raw byte counts behind byte_fields, which buffer_from_bytes
// and ratio_from_bytes work from.
//
// Shared by the custom fetcher, where it builds the whole result, and the
// UNIT3D one, where it reads nested values a fork adds to /api/user. Within
// one map the paths are read in sorted order and the first one present wins,
// so two paths naming the same field ("class.requirements.age.have" and
// "next_class.requirements.age.have", either of which may be missing) give
// the same answer on every fetch.
func mapPaths(raw map[string]any, api *defs.CustomAPI) (map[string]any, map[string]int64) {
	out := map[string]any{}
	// each calls set for every path in m that is present, in sorted order,
	// skipping a field an earlier path of the same map already filled. set
	// reports whether it filled the field.
	each := func(m map[string]string, set func(canonical string, v any) bool) {
		done := map[string]bool{}
		for _, jsonPath := range slices.Sorted(maps.Keys(m)) {
			canonical := m[jsonPath]
			if done[canonical] {
				continue
			}
			if v := nested(raw, jsonPath); v != nil {
				done[canonical] = set(canonical, v)
			}
		}
	}

	// Direct field mappings (dot-notation paths).
	each(api.FieldMap, func(canonical string, v any) bool {
		switch val := v.(type) {
		case string:
			out[canonical] = normalizeCanonicalString(canonical, val)
		case float64:
			// Ratio/points fields stay float; other numerics are counts.
			// seeding_points is NexusPHP's second bonus currency (做种积分),
			// fractional like bonus_points.
			if canonical == "ratio" || canonical == "bonus_points" || canonical == "seeding_points" || canonical == "fl_tokens" {
				out[canonical] = val
			} else {
				out[canonical] = int(val)
			}
		default:
			return false
		}
		return true
	})

	// Summed count fields. Parts may be missing, but a sum of none is unknown
	// rather than 0.
	for canonical, paths := range api.SumFields {
		var total float64
		found := false
		for _, p := range paths {
			if v := nested(raw, p); v != nil {
				total += parse.AnyFloat(v)
				found = true
			}
		}
		if found {
			out[canonical] = int(total)
		}
	}

	// Unix-second fields → YYYY-MM-DD.
	each(api.UnixFields, func(canonical string, v any) bool {
		seconds := int64(parse.AnyFloat(v))
		if seconds > 0 {
			out[canonical] = time.Unix(seconds, 0).UTC().Format("2006-01-02")
		}
		return seconds > 0
	})

	// Account-age seconds → the YYYY-MM-DD that long ago.
	each(api.AgeFields, func(canonical string, v any) bool {
		seconds := int64(parse.AnyFloat(v))
		if seconds > 0 {
			out[canonical] = now().Add(-time.Duration(seconds) * time.Second).UTC().Format("2006-01-02")
		}
		return seconds > 0
	})

	// Byte fields → size strings (raw values kept for buffer calc).
	rawBytes := map[string]int64{}
	each(api.ByteFields, func(canonical string, v any) bool {
		b, ok := byteCount(v)
		if !ok {
			return false
		}
		rawBytes[canonical] = b
		out[canonical] = parse.BytesToSize(b)
		return true
	})

	// Summed byte fields → size strings.
	for canonical, paths := range api.SumBytesFields {
		var total int64
		found := false
		for _, p := range paths {
			if v := nested(raw, p); v != nil {
				total += int64(parse.AnyFloat(v))
				found = true
			}
		}
		if found {
			out[canonical] = parse.BytesToSize(total)
		}
	}
	return out, rawBytes
}

// byteCount is a byte count a tracker sent, as a number or as text, or false
// for anything else ("N/A", an object), which isn't a count of 0.
func byteCount(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case string:
		f, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(n), ",", ""), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return int64(f), true
	}
	return 0, false
}

// classKey renders a class value as a ClassMap lookup key: a JSON number
// becomes its integer form (3.0 → "3"), a string is used as-is.
func classKey(v any) string {
	switch n := v.(type) {
	case float64:
		return strconv.Itoa(int(n))
	case string:
		return n
	default:
		return fmt.Sprintf("%v", v)
	}
}

// anyTruthy reports whether a JSON value is "set": a non-zero number, a true
// boolean, or a string that isn't empty/"false"/"0".
func anyTruthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case float64:
		return t != 0
	case string:
		return t != "" && t != "0" && !strings.EqualFold(t, "false")
	default:
		return false
	}
}

// plainSpaces turns non-breaking spaces (regular and narrow) into plain ones.
// UNIT3D formats its sizes with them ("8.27\u00a0TiB"), and Go's \s, so every
// size pattern in internal/parse, doesn't match one.
var plainSpaces = strings.NewReplacer("\u00a0", " ", "\u202f", " ")

// normalizeCanonicalString cleans up string values per canonical field, so
// defs don't each need conversion machinery:
//   - every field: non-breaking spaces become plain ones.
//   - join_date: trimmed, and ISO datetimes ("2022-01-01T00:00:00+00:00") →
//     date only. Other text is left whole.
//   - ratio/real_ratio: "Inf"/"∞" (downloaded = 0) → "Infinity", which the
//     frontend parses to a real Infinity and renders as ∞ (green).
//
// Shared by the custom and UNIT3D fetchers. It was custom-only until a UNIT3D
// tracker (HHD) started returning a join date from /api/user: stock UNIT3D
// doesn't report one at all, so the UNIT3D path had never needed it.
func normalizeCanonicalString(canonical, v string) string {
	v = plainSpaces.Replace(v)
	switch canonical {
	case "join_date":
		v = strings.TrimSpace(v)
		if len(v) > 10 && (v[10] == 'T' || v[10] == ' ') {
			if _, err := time.Parse(time.DateOnly, v[:10]); err == nil {
				return v[:10]
			}
		}
	case "ratio", "real_ratio":
		if strings.EqualFold(v, "inf") || v == "∞" {
			return "Infinity"
		}
	}
	return v
}

// nested traverses a map using a dot-notation path, e.g. "leeching.count".
func nested(m map[string]any, path string) any {
	parts := strings.SplitN(path, ".", 2)
	val, ok := m[parts[0]]
	if !ok {
		return nil
	}
	if len(parts) == 1 {
		return val
	}
	sub, ok := val.(map[string]any)
	if !ok {
		return nil
	}
	return nested(sub, parts[1])
}

// ── Shared HTTP helpers ──────────────────────────────────────────────────────

func (c *Client) getBody(url string, headers map[string]string, identify string) ([]byte, *Error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, errf("request_error", err)
	}
	ident.Apply(req, identify)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, errf(classifyNetErr(err), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errf(fmt.Sprintf("http_%d", resp.StatusCode), fmt.Errorf("http %d", resp.StatusCode))
	}
	body, err := netguard.ReadLimited(resp.Body, netguard.MaxResponseBytes)
	if err != nil {
		return nil, errf("read_error", err)
	}
	return body, nil
}

func (c *Client) getJSON(url string, headers map[string]string, identify string) (map[string]any, *Error) {
	body, ferr := c.getBody(url, headers, identify)
	if ferr != nil {
		return nil, ferr
	}
	var data map[string]any
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, errf("parse_error", err)
	}
	return data, nil
}

func classifyNetErr(err error) string {
	msg := err.Error()
	if strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline") {
		return "timeout"
	}
	return "connection_error"
}
