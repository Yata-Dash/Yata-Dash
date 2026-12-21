package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/scrape"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
)

// CheckResult is the outcome of one connectivity check (API or scrape).
//
//	ok             — the request succeeded (Detail = store_error when what
//	                 came back could not be stored)
//	fail           — a request was made but failed (Detail = error kind)
//	not_configured — a required credential is missing (Detail = which one)
//	not_applicable — this tracker doesn't use this method (Detail = why)
//	blocked        — testing now would break the scrape rate limits
//	                 (Detail = cooldown | daily_limit), or they can't be
//	                 checked (ledger_error); try again later
//	untested       — nothing was sent (Detail = save_to_test: an unsaved
//	                 tracker's profile page is only tested once it is saved)
type CheckResult struct {
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
	Fields int    `json:"fields,omitempty"`
	// At and Source are set on results read back for the table: when this
	// outcome was recorded and whether a Test or an ordinary refresh recorded
	// it. Absent on a live test's own response and on a static state.
	At     int64  `json:"at,omitempty"`
	Source string `json:"source,omitempty"` // test | refresh
}

// TrackerTestResult is the combined API + scrape connectivity test for one
// tracker, so the user can see exactly which of the two (or both) work.
type TrackerTestResult struct {
	API      CheckResult `json:"api"`
	Scrape   CheckResult `json:"scrape"`
	TestedAt int64       `json:"tested_at"` // unix seconds
}

// Test outcomes are kept in the store (tracker_checks), one row per channel,
// alongside the outcomes ordinary refreshes record — see storeTestResult and
// recordCheck. Until 2026-09 they lived in a sync.Map, so the table read "Not
// tested" after every restart and knew nothing of the refresh that had just
// failed with an expired cookie.

// pendingTest is a test result whose CREDENTIALS DIFFER from what's currently
// saved (the user tested unsaved form edits). It is promoted to testResults
// only if the tracker is then saved with matching credentials — see
// promoteOrDiscardPendingTest — so "test → save" shows the result in the
// table pill, but "test → cancel" never does (nothing is saved to match
// against, so the pending entry just sits there inert).
type pendingTest struct {
	Result        TrackerTestResult
	APIKey        string
	SessionCookie string
	Username      string
	URL           string
}

var pendingTestResults sync.Map // trackerID → pendingTest

// testOverrides is the optional body for POST /api/trackers/{id}/test — lets
// the edit panel test values still in the form (unsaved) instead of only
// what's persisted, e.g. checking a freshly pasted cookie before Save. Same
// pointer + masked-sentinel semantics as trackerPayload/applyPayload
// (trackers.go): absent field = use the stored value; maskedKey = unchanged;
// anything else (including "") = the value to test with. NEVER persisted.
// The stored value is used only on the stored origin.
type testOverrides struct {
	APIKey        *string `json:"api_key"`
	SessionCookie *string `json:"session_cookie"`
	Username      *string `json:"username"`
	URL           *string `json:"url"`
}

// applyTestOverrides mutates an in-memory copy of a stored tracker for one
// test run. Mirrors applyPayload's masked-sentinel rules for just these four
// fields — deliberately NOT the full payload, so a stray field in the body
// can never affect anything but what's being tested.
// Including the origin rule: a url override on another origin never gets the
// stored secrets, or a Test could send them to any host.
func applyTestOverrides(t *models.Tracker, p testOverrides) {
	storedURL := t.URL
	if p.URL != nil && strings.TrimSpace(*p.URL) != "" {
		t.URL = strings.TrimRight(strings.TrimSpace(*p.URL), "/")
	}
	keepStored := storedSecretFollows(storedURL, t.URL)
	switch {
	case p.APIKey != nil && *p.APIKey != maskedKey:
		t.APIKey = strings.TrimSpace(*p.APIKey)
	case !keepStored:
		t.APIKey = ""
	}
	switch {
	case p.SessionCookie != nil && *p.SessionCookie != maskedKey:
		t.SessionCookie = strings.TrimSpace(*p.SessionCookie)
	case !keepStored:
		t.SessionCookie = ""
	}
	if p.Username != nil {
		t.Username = strings.TrimSpace(*p.Username)
	}
}

// promoteOrDiscardPendingTest runs after a tracker save (updateTracker,
// trackers.go): a pending test result from testing unsaved form values is
// promoted to testResults only if the just-saved credentials match exactly
// what was tested — otherwise it's discarded as stale.
func promoteOrDiscardPendingTest(d *Deps, saved models.Tracker) {
	v, ok := pendingTestResults.Load(saved.ID)
	if !ok {
		return
	}
	pendingTestResults.Delete(saved.ID)
	p := v.(pendingTest)
	if p.APIKey == saved.APIKey && p.SessionCookie == saved.SessionCookie &&
		p.Username == saved.Username && p.URL == saved.URL {
		storeTestResult(d, saved.ID, p.Result)
	}
}

// storeTestResult records both halves of a Test as the tracker's last
// outcomes, dated to the test.
func storeTestResult(d *Deps, id string, res TrackerTestResult) {
	recordCheck(d, id, "api", res.API, "test", res.TestedAt)
	recordCheck(d, id, "scrape", res.Scrape, "test", res.TestedAt)
}

// recordCheck writes one channel's outcome. Static states (not_applicable,
// blocked) are not outcomes — nothing happened — and are worked out afresh
// on read instead, so they never go stale: a tracker switched to API-only is
// "N/A" the moment it is, not until its next attempt.
func recordCheck(d *Deps, id, channel string, c CheckResult, source string, at int64) {
	switch c.Status {
	case "ok", "fail", "not_configured":
	default:
		return
	}
	// Kept by the store when it can't be written, so the table still shows it.
	if err := d.DB.RecordCheck(store.Check{
		TrackerID: id, Channel: channel, At: at,
		Status: c.Status, Detail: c.Detail, Fields: c.Fields, Source: source,
	}); err != nil && !gone(err) {
		d.logErrorf("checks: could not store the %s outcome for %s: %v", channel, id, err)
	}
}

// recordRefreshCheck is recordCheck for an ordinary refresh's API fetch: a
// pre-flight failure (no key, no username) is a configuration state, not a
// failed contact, and reads as "Not set up" like it does in a Test. A
// store_error is a tracker that answered, as in a Test.
func recordRefreshCheck(d *Deps, id, channel, errKind string, fields int) {
	c := CheckResult{Status: "ok", Fields: fields}
	switch {
	case errKind == "":
	case errKind == "store_error":
		c.Detail = errKind
	case isPreflightKind(errKind):
		c = CheckResult{Status: "not_configured", Detail: errKind}
	default:
		c = CheckResult{Status: "fail", Detail: errKind}
	}
	recordCheck(d, id, channel, c, "refresh", time.Now().Unix())
}

// POST /api/trackers/{id}/test — actively test the tracker's API and profile
// scrape and return which works. An optional JSON body overrides api_key/
// session_cookie/username/url with current-but-unsaved form values (see
// testOverrides). Caches the result for the table indicator — but ONLY when
// the tested credentials match what's actually saved; a test of edited
// values goes to pendingTestResults instead (see promoteOrDiscardPendingTest).
func testTracker(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		// After the body, so a tracker removed while it arrived isn't tested.
		t, ok := d.Cfg.Tracker(chi.URLParam(r, "id"))
		if !ok {
			jsonError(w, "tracker not found", http.StatusNotFound)
			return
		}
		orig := t // stored credentials, to tell whether overrides changed anything
		if len(bytes.TrimSpace(body)) > 0 {
			var p testOverrides
			if err := json.Unmarshal(body, &p); err != nil {
				jsonError(w, "invalid JSON", http.StatusBadRequest)
				return
			}
			moveURL(d, p.URL)
			applyTestOverrides(&t, p) // in-memory copy only — never persisted
		}

		res := runTrackerTest(d, t)
		if t.APIKey == orig.APIKey && t.SessionCookie == orig.SessionCookie &&
			t.Username == orig.Username && t.URL == orig.URL {
			storeTestResult(d, t.ID, res)
			pendingTestResults.Delete(t.ID) // a fresh matching test supersedes any stale pending one
		} else {
			pendingTestResults.Store(t.ID, pendingTest{
				Result: res, APIKey: t.APIKey, SessionCookie: t.SessionCookie,
				Username: t.Username, URL: t.URL,
			})
		}
		// Level follows the outcome: a user asked for this test, so a failed
		// or rate-limit-blocked check is a warning, not a routine info line.
		msg := fmt.Sprintf("test: %s (%s) — api=%s scrape=%s",
			trackerLabel(d, t), t.ID, fmtCheck(res.API), fmtCheck(res.Scrape))
		if res.API.Status == "fail" || res.Scrape.Status == "fail" ||
			res.Scrape.Status == "blocked" {
			d.logWarnf("%s", msg)
		} else {
			d.logInfof("%s", msg)
		}
		jsonOK(w, res)
	}
}

// adhocTestID is the throwaway tracker ID used for POST /api/trackers/test-adhoc
// (Add-mode Test button, testing a tracker that hasn't been added yet). It is
// never used for anything persisted (see runAdhocTest's persist=false), so
// there is no risk of it colliding with — or leaking state to/from — a real
// tracker's rate-limit ledger or cached stats. Fixed rather than randomised:
// it's never written anywhere, so uniqueness buys nothing, and a readable
// constant makes it obvious in passing (e.g. a stack trace) that it's not a
// real tracker.
const adhocTestID = "adhoc-test"

// POST /api/trackers/test-adhoc — ad-hoc connectivity test for a tracker
// that hasn't been added yet (Add-mode Test button). Body = the full add
// form payload (trackerPayload — reused as-is; fields the add form doesn't
// send, e.g. targets, are simply absent). Resolves def/type from the URL the
// same way createTracker does, builds a synthetic unpersisted Tracker, and
// runs the same checks with persist=false so nothing touches a real
// tracker's bookkeeping. Never cached (no real ID exists yet) — modal
// display only.
func testAdhocTracker(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var p trackerPayload
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			jsonError(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		if p.URL == nil || strings.TrimSpace(*p.URL) == "" {
			jsonError(w, "url is required", http.StatusBadRequest)
			return
		}
		moveURL(d, p.URL)
		t := models.Tracker{
			ID:  adhocTestID,
			URL: strings.TrimRight(strings.TrimSpace(*p.URL), "/"),
		}
		if td, ok := d.Reg.TrackerByURL(t.URL); ok {
			t.Type = td.Type
		}
		applyPayload(&t, p) // an explicit type/credentials selection wins over the def match
		if t.Type == "" {
			t.Type = models.TypeUnknown
		}
		jsonOK(w, runAdhocTest(d, t))
	}
}

// GET /api/trackers/test-status — each tracker's last known outcome per
// channel, from Tests and refreshes alike (the trackers table reads this on
// load). A channel with nothing recorded gets its static state where one
// exists — "N/A" for a scrape-only tracker's API, "Not set up" for a missing
// cookie — and is left out where the only honest answer is "not tried yet".
// A tracker with neither channel known is absent.
func testStatusAll(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		jsonOK(w, currentTestStatus(d))
	}
}

func currentTestStatus(d *Deps) map[string]TrackerTestResult {
	stored, err := d.DB.Checks()
	if err != nil {
		d.logWarnf("test-status: %v", err)
	}
	out := map[string]TrackerTestResult{}
	for _, t := range shownTrackers(d) {
		api, okAPI := resolveCheck(stored[t.ID]["api"], func() (CheckResult, bool) { return apiStatic(d, t) })
		scr, okScr := resolveCheck(lastScrapeCheck(d, t.ID, stored[t.ID]["scrape"]), func() (CheckResult, bool) { return scrapeStatic(d, t) })
		if !okAPI && !okScr {
			continue
		}
		res := TrackerTestResult{API: api, Scrape: scr}
		if api.At > res.TestedAt {
			res.TestedAt = api.At
		}
		if scr.At > res.TestedAt {
			res.TestedAt = scr.At
		}
		out[t.ID] = res
	}
	return out
}

// lastScrapeCheck is the stored scrape outcome, or — when there is none yet
// — the tail of the scrape log, which has recorded every attempt's outcome
// for far longer. A tracker scraped once a day would otherwise read "Not
// tried yet" for up to a day after an upgrade, with the answer sitting in
// the next table over.
func lastScrapeCheck(d *Deps, id string, stored store.Check) store.Check {
	if stored.Status != "" {
		return stored
	}
	h, err := d.DB.GetScrapeHealth(id)
	if err != nil || h.LastAt == 0 {
		return stored
	}
	c := store.Check{TrackerID: id, Channel: "scrape", At: h.LastAt, Status: "ok", Source: "refresh"}
	if !h.LastOK {
		c.Status, c.Detail = "fail", h.LastKind
	}
	return c
}

// resolveCheck is the channel's static state when it has one — the present
// configuration outranks any past outcome, so a key removed today is "not
// set up" now and not "working" as of last night — else the stored outcome,
// else an "untested" placeholder (ok=false).
func resolveCheck(c store.Check, static func() (CheckResult, bool)) (CheckResult, bool) {
	if s, ok := static(); ok {
		return s, true
	}
	if c.Status != "" {
		return CheckResult{Status: c.Status, Detail: c.Detail, Fields: c.Fields, At: c.At, Source: c.Source}, true
	}
	return CheckResult{Status: "untested"}, false
}

// fmtCheck renders one check outcome for the log line, keeping the detail
// ("fail" alone hides WHY — connection_error vs rate limit vs bad key).
func fmtCheck(c CheckResult) string {
	if c.Detail == "" {
		return c.Status
	}
	return c.Status + ":" + c.Detail
}

// runTrackerTest runs both checks for a REAL saved tracker. On success it
// persists the freshly fetched data (a test doubles as a refresh) — the
// scrape, being a real request, also records a rate-limit attempt just like
// a normal scrape.
func runTrackerTest(d *Deps, t models.Tracker) TrackerTestResult {
	return TrackerTestResult{
		API:      testAPI(d, t, true),
		Scrape:   testScrape(d, t, true),
		TestedAt: time.Now().Unix(),
	}
}

// runAdhocTest runs the same two checks for a tracker that was never added
// (POST /api/trackers/test-adhoc). persist=false keeps the API result out of
// every store keyed by Tracker.ID, so an ad-hoc test can never corrupt a real
// tracker's history and never needs cleaning up. Its scrape check sends
// nothing (see testScrape).
func runAdhocTest(d *Deps, t models.Tracker) TrackerTestResult {
	return TrackerTestResult{
		API:      testAPI(d, t, false),
		Scrape:   testScrape(d, t, false),
		TestedAt: time.Now().Unix(),
	}
}

// apiStatic is what can be said about a tracker's API channel without
// sending anything: opted out, no API, or a missing credential. ok=false
// means a request would be made — the answer is whatever it last returned.
func apiStatic(d *Deps, t models.Tracker) (CheckResult, bool) {
	// Opt-out is a hard stop for the API too — a "Test" must never contact a
	// tracker whose operator asked not to be supported (testScrape enforces the
	// same via the scrape policy).
	if _, opted := d.Reg.OptOut(t.URL); opted {
		return CheckResult{Status: "not_applicable", Detail: "opted_out"}, true
	}
	// A shut-down tracker is not contacted, so an outcome recorded before it
	// closed must not go on reading as its status.
	if _, retired := d.Reg.Retired(t.URL); retired {
		return CheckResult{Status: "not_applicable", Detail: "retired"}, true
	}
	kind := d.Reg.APIKind(t.URL, t.Type)
	if kind == "none" {
		return CheckResult{Status: "not_applicable", Detail: "scrape_only"}, true
	}
	// Real APIs need a credential (a key, or the session cookie for one that
	// signs in with it), and some also select the account by name — surface
	// these as "not configured" rather than letting the fetcher return a raw
	// error. Both needs come from the def (its auth_method, a "{username}" in
	// the endpoint, or a declared required field), so a new tracker family is
	// covered without editing this check.
	if kind != "demo" {
		if apiSignsInWithCookie(d, t, kind) {
			if strings.TrimSpace(t.SessionCookie) == "" {
				return CheckResult{Status: "not_configured", Detail: "no_cookie"}, true
			}
		} else if strings.TrimSpace(t.APIKey) == "" {
			return CheckResult{Status: "not_configured", Detail: "no_key"}, true
		}
		if needsUsername(d, t.URL, d.Reg.TypeKeyFor(t.URL, t.Type)) && strings.TrimSpace(t.Username) == "" {
			return CheckResult{Status: "not_configured", Detail: "no_username"}, true
		}
	}
	return CheckResult{}, false
}

// apiSignsInWithCookie reports whether the tracker's API takes the session
// cookie as its credential (auth_method session_cookie) rather than a key.
// Only the custom fetcher reads it: on a UNIT3D or Gazelle tracker, an api
// block without a path only adds field mappings, and the key still signs in.
func apiSignsInWithCookie(d *Deps, t models.Tracker, kind string) bool {
	if kind != "custom" {
		return false
	}
	api := d.Reg.ResolveCustomAPI(t.URL, d.Reg.TypeKeyFor(t.URL, t.Type))
	return api != nil && api.AuthMethod == "session_cookie"
}

// scrapeStatic is the same for the scrape channel, from the scrape policy.
// A rate-limit hold (cooldown, daily cap) is not a static state — it says
// what would happen NOW, not what the channel is — so it is left to a Test.
func scrapeStatic(d *Deps, t models.Tracker) (CheckResult, bool) {
	if t.Type == "test" {
		return CheckResult{Status: "not_applicable", Detail: "no_scrape_support"}, true
	}
	rs := d.Reg.ResolveScrape(t.URL, t.Type)
	pol := scrape.Evaluate(d.Cfg.Settings(), t, rs, d.DB, time.Now())
	if pol.Allowed {
		return CheckResult{}, false
	}
	switch pol.Reason {
	case "opted_out", "retired", "not_approved", "api_only", "no_scrape_support", "scrape_disabled":
		return CheckResult{Status: "not_applicable", Detail: pol.Reason}, true
	case "no_username", "no_cookie":
		return CheckResult{Status: "not_configured", Detail: pol.Reason}, true
	}
	return CheckResult{}, false
}

func testAPI(d *Deps, t models.Tracker, persist bool) CheckResult {
	if c, static := apiStatic(d, t); static {
		return c
	}
	fields, ferr := d.Fetch.Fetch(t)
	if ferr != nil {
		// Full detail (e.g. a raw-body snippet on parse_error) is deliberately
		// NOT part of CheckResult — the UI only ever shows the short Kind via
		// friendlyDetail's fixed map. Log it here so a failure is diagnosable
		// from the server log without re-querying the tracker.
		d.logWarnf("test: %s (%s) — api fetch detail: %v", trackerLabel(d, t), t.ID, ferr)
		return CheckResult{Status: "fail", Detail: ferr.Kind}
	}
	if persist {
		if err := d.Stats.SaveAPI(t.ID, fields); err != nil {
			// The tracker answered, so the channel works; what it sent is not
			// stored, and the result says so rather than plain success.
			if !gone(err) {
				d.logErrorf("test: %s (%s) — could not save the fetched stats: %v", trackerLabel(d, t), t.ID, err)
			}
			return CheckResult{Status: "ok", Detail: "store_error", Fields: len(fields)}
		}
	}
	return CheckResult{Status: "ok", Fields: len(fields)}
}

func testScrape(d *Deps, t models.Tracker, persist bool) CheckResult {
	// Demo trackers never scrape.
	if t.Type == "test" {
		return CheckResult{Status: "not_applicable", Detail: "no_scrape_support"}
	}

	rs := d.Reg.ResolveScrape(t.URL, t.Type)

	// An unsaved tracker (persist=false, the Add form's Test) has no scrape
	// log of its own, so its profile page is never requested: each click
	// would reach the tracker outside every cooldown and daily cap. The
	// policy still runs, so what can be said without a request (scraping
	// disabled, no cookie) is said.
	if !persist {
		if pol := scrape.Evaluate(d.Cfg.Settings(), t, rs, d.DB, time.Now()); !pol.Allowed {
			return policyCheck(pol)
		}
		return CheckResult{Status: "untested", Detail: "save_to_test"}
	}

	// Hold the per-tracker lock across evaluate→scrape→record (same contract
	// as runScrape) so a test can never race a refresh into double-hitting the
	// tracker — and evaluate the SAME policy cascade. A test that bypassed
	// cooldowns or daily caps would let the Test button hammer a tracker;
	// rate limits protect users' accounts and must stay airtight.
	mu := lockScrape(t.ID)
	defer mu.Unlock()
	if removed(d, t.ID) {
		return CheckResult{Status: "not_applicable", Detail: "removed"}
	}
	pol := scrape.Evaluate(d.Cfg.Settings(), t, rs, d.DB, time.Now())
	if !pol.Allowed {
		return policyCheck(pol)
	}

	spec := scrape.Spec{
		ExtraLabels:     rs.Labels,
		ProfilePath:     rs.ProfilePath,
		EventTitleClass: rs.EventTitleClass,
		StatCardClasses: rs.StatCardClasses,
		PresenceFlags:   rs.PresenceFlags,
		Identify:        rs.Identify,
		Gazelle:         d.Reg.TypeKeyFor(t.URL, t.Type) == gazelleANTNEBType,
		KnownUserID:     mergedString(d, t.ID, "user_id"),
	}
	result, serr := scrape.Profile(t, spec)
	recordScrapeAttempt(d, t, serr, len(result))
	if serr != nil {
		return CheckResult{Status: "fail", Detail: serr.Kind}
	}
	if len(result) > 0 {
		if _, err := saveScrapeResult(d, t, result); err != nil {
			if !gone(err) {
				d.logErrorf("test: %s (%s) — could not save the scraped stats: %v", trackerLabel(d, t), t.ID, err)
			}
			return CheckResult{Status: "ok", Detail: "store_error", Fields: len(result)}
		}
	}
	return CheckResult{Status: "ok", Fields: len(result)}
}

// policyCheck is a refused scrape policy as a check result.
func policyCheck(pol scrape.Policy) CheckResult {
	switch pol.Reason {
	case "opted_out", "retired", "not_approved", "api_only", "no_scrape_support", "scrape_disabled":
		return CheckResult{Status: "not_applicable", Detail: pol.Reason}
	case "no_username", "no_cookie":
		return CheckResult{Status: "not_configured", Detail: pol.Reason}
	default: // cooldown | daily_limit | ledger_error — a request now could break the limits
		return CheckResult{Status: "blocked", Detail: pol.Reason}
	}
}
