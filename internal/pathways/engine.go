package pathways

import (
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/parse"
)

// ─────────────────────────────────────────────────────────────────────────────
// Inputs
// ─────────────────────────────────────────────────────────────────────────────

// Stats is a user's current numbers on one tracker. -1 = unknown.
type Stats struct {
	// Group is the rank the tracker says the account holds. "" = unknown.
	Group           string
	AgeDays         float64
	UploadedGiB     float64
	RealUploadedGiB float64
	DownloadedGiB   float64
	Ratio           float64
	SeedSizeGiB     float64
	AvgSeedSec      float64
	// AvgSeedEstimated: AvgSeedSec reads high, so reaching a requirement by
	// it proves nothing.
	AvgSeedEstimated bool
	TotalSeedSec     float64
	// Counts is every numeric stat the tracker reports, by field, for a rank's
	// min_counts. A field not in it is unknown.
	Counts      map[string]float64
	Uploads     float64
	Adoptions   float64
	BonusPoints float64
}

// Rates are growth estimates from recent history (per day; 0 = unknown).
type Rates struct {
	UploadGiB        float64
	DownloadGiB      float64
	TotalTransferGiB float64
	SeedSizeGiB      float64
	Bonus            float64
}

// UserTracker is one of the user's configured trackers mapped into the
// pathway dataset.
type UserTracker struct {
	TrackerID   string
	PathwayName string
	DefKey      string
	Stats       Stats
	Rates       Rates
	// Disabled marks a tracker the user keeps as a membership record only
	// (imported/def-less, stats never refresh). Its routes are still real, so
	// it can start a path — but nothing about its progress is measurable, so
	// evalStep forces HasUnknown and it can never read as "ready".
	Disabled bool
}

// ─────────────────────────────────────────────────────────────────────────────
// Outputs (JSON-shaped for the API)
// ─────────────────────────────────────────────────────────────────────────────

// ReqProgress is the evaluation of one requirement for display.
// When Kind is set, Have/Need (+texts) carry quantitative progress so the UI
// can render a bar: Have -1 = unknown current value.
type ReqProgress struct {
	Label   string  `json:"label"`
	Met     bool    `json:"met"`
	ETADays float64 `json:"eta_days"` // 0 when met; -1 unknown
	Note    string  `json:"note,omitempty"`

	Kind     string  `json:"kind,omitempty"` // uploaded|seed_size|ratio|seedtime|uploads|bonus|age
	Have     float64 `json:"have,omitempty"`
	Need     float64 `json:"need,omitempty"`
	HaveText string  `json:"have_text,omitempty"`
	NeedText string  `json:"need_text,omitempty"`

	// Unavail marks a row that cannot be measured against live stats at all,
	// and why. The UI renders these the way an untrackable target renders —
	// a dashed empty track and a plain-language reason — instead of a bare
	// "?", because the three cases need different answers from the user:
	//   "stat"  — a real stat this tracker doesn't report (note that a zero is
	//             often simply omitted, so a requirement can start tracking
	//             itself the moment the value moves off 0)
	//   "text"  — community free text that will never be a stat ("2 more
	//             proofs"): check it yourself on the tracker
	//   "class" — a class with no group data in Yata's def for this tracker
	// The requirement always still applies — unavailable is not "met".
	Unavail string `json:"unavail,omitempty"`

	// Approx marks a row met, or measured, only by a stand-in stat: total
	// uploads for the route's "personal" or "seeded" ones. It is a guide, so a
	// step that relies on it is never reported as ready for certain.
	Approx bool `json:"approx,omitempty"`

	// HasUnknown marks a class row whose ETADays is a LOWER BOUND: some
	// component couldn't be projected but the known parts (account age in
	// particular — always exact, never compressible) still give a floor.
	// Rendered as "N+".
	HasUnknown bool `json:"has_unknown,omitempty"`

	// Classes is the per-class breakdown for "reach class X (or Y)" reqs:
	// every listed alternative with its full requirement bars.
	Classes []ClassEval `json:"classes,omitempty"`

	// AnyOf is the breakdown of an "A or B and C" requirement (Kind
	// "any_of"): every alternative with its own rows, ONE of which must be
	// met in full. Met/ETADays above describe the requirement as a whole.
	AnyOf [][]ReqProgress `json:"any_of,omitempty"`
}

// ClassEval is the evaluation of one group/class a route requires.
// With HasUnknown, ETADays is the floor from the known components.
type ClassEval struct {
	Name string `json:"name"`
	Met  bool   `json:"met"`
	// Held: met because the account holds this rank or a higher one, though
	// its stats no longer reach the targets. Reqs and AnyOf are then empty.
	Held bool `json:"held,omitempty"`
	// Buy: every target is reached, but the rank still has to be bought.
	Buy        bool    `json:"buy,omitempty"`
	ETADays    float64 `json:"eta_days"`
	HasUnknown bool    `json:"has_unknown,omitempty"`
	Fastest    bool    `json:"fastest,omitempty"`
	// bought: a rank to buy, not yet held. Its targets don't give it, so a
	// time to reach them is a floor.
	bought bool
	Reqs   []ReqProgress   `json:"reqs"`             // base requirements (ALL must be met)
	AnyOf  [][]ReqProgress `json:"any_of,omitempty"` // alternatives (ONE must be met)
}

// Step is one edge of a path with its evaluated requirements.
// ETADays is the maximum of the KNOWN requirement ETAs — when HasUnknown is
// set it is a LOWER BOUND (account age in particular is always known and
// non-compressible), displayed as "N+".
type Step struct {
	From       string        `json:"from"`
	To         string        `json:"to"`
	Days       int           `json:"days"`
	ReqsRaw    string        `json:"reqs_raw"`
	Updated    string        `json:"updated,omitempty"`
	Reqs       []ReqProgress `json:"reqs"`
	ETADays    float64       `json:"eta_days"`
	HasUnknown bool          `json:"has_unknown"` // some requirement not estimable → ETADays is a floor
	Estimated  bool          `json:"estimated"`   // true beyond the first hop (no live stats)
	// PaceDays is how long the step should take at the account's recent pace:
	// the account age it needs, and the time each projectable stat (upload,
	// seed size, bonus points, seed time) takes to grow at its recent daily
	// rate. A later hop carries its community estimate (ETADays). -1 means no
	// estimate: the join date is unknown, the start tracker is disabled, or
	// the projection runs past PaceHorizonDays.
	PaceDays float64 `json:"pace_days"`
	// PaceUnknown: some unmet requirement can't be projected (a ratio, an
	// upload count, a stat with no recent growth), so PaceDays is a floor.
	PaceUnknown bool `json:"pace_unknown,omitempty"`
	// DefNote is extra context from the FROM tracker's def invite_requirements
	// (shown distinctly from the community reqs_raw text).
	DefNote string `json:"def_note,omitempty"`
}

// Path is a full chain from one of the user's trackers to the target.
// TotalETADays sums every step's known ETA — steps in a chain are strictly
// sequential (you must reach hop 1's class before hop 2's clock starts), so
// known components always accumulate. With HasUnknown it's a lower bound.
type Path struct {
	StartTrackerID string  `json:"start_tracker_id"`
	StartName      string  `json:"start_name"`
	Steps          []Step  `json:"steps"`
	TotalETADays   float64 `json:"total_eta_days"`
	HasUnknown     bool    `json:"has_unknown"` // some requirement couldn't be estimated → total is a floor
	// PaceDays sums the steps' PaceDays: the whole path at the account's
	// recent pace, and what paths are ranked by. -1 when any step has none.
	PaceDays    float64 `json:"pace_days"`
	PaceUnknown bool    `json:"pace_unknown,omitempty"`
	// StartDisabled: the path starts from a disabled tracker, so no stat is
	// measurable. The UI badges it and shows no time estimate; these paths
	// also rank below every enabled tracker's path.
	StartDisabled bool `json:"start_disabled,omitempty"`
}

// Suggestion is an intermediate tracker that can reach the target, offered
// when the user has no direct route.
type Suggestion struct {
	Name    string `json:"name"`
	Days    int    `json:"days"`
	Reqs    string `json:"reqs"`
	Updated string `json:"updated,omitempty"`
}

// Result is the full answer for one target.
type Result struct {
	Target      string       `json:"target"`
	Source      SourceInfo   `json:"source"` // attribution for the disclosure
	Direct      bool         `json:"direct"` // user has at least one 1-hop path
	Paths       []Path       `json:"paths"`
	Suggestions []Suggestion `json:"suggestions,omitempty"`
}

const (
	maxDepth = 3
	maxPaths = 8
)

// FindPaths computes ranked paths from the user's trackers to target.
// groupsFor returns the def groups for a pathway tracker name ("" def key =
// no def); inviteReqsFor returns a tracker's def-level invite requirements
// (nil = none — the common case). The first hop is evaluated against live
// stats; later hops use the community estimates and are marked Estimated.
func FindPaths(d *Data, users []UserTracker, target string,
	groupsFor func(pathwayName string) []defs.GroupDef,
	inviteReqsFor func(pathwayName string) *defs.InviteReqs) Result {
	res := Result{Target: target, Source: d.Source}

	userByName := map[string]UserTracker{}
	for _, u := range users {
		userByName[u.PathwayName] = u
	}

	for _, u := range users {
		if u.PathwayName == target {
			continue // already there
		}
		var walk func(at string, visited map[string]bool, steps []Step)
		walk = func(at string, visited map[string]bool, steps []Step) {
			if len(steps) >= maxDepth {
				return
			}
			visited[at] = true
			defer delete(visited, at)
			for _, r := range d.From(at) {
				if !r.Active || visited[r.To] {
					continue
				}
				if _, isOwn := userByName[r.To]; isOwn && r.To != target {
					continue // routing through a tracker the user already has adds nothing
				}
				step := evalStep(r, u, len(steps) == 0, d, groupsFor, inviteReqsFor)
				next := append(append([]Step(nil), steps...), step)
				if r.To == target {
					res.Paths = append(res.Paths, buildPath(u, next))
					continue
				}
				walk(r.To, visited, next)
			}
		}
		walk(u.PathwayName, map[string]bool{}, nil)
	}

	for _, p := range res.Paths {
		if len(p.Steps) == 1 {
			res.Direct = true
			break
		}
	}

	sort.Slice(res.Paths, func(i, j int) bool {
		a, b := res.Paths[i], res.Paths[j]
		// Paths from disabled trackers rank below every measurable one, so
		// they also lose first to the maxPaths truncation.
		if a.StartDisabled != b.StartDisabled {
			return !a.StartDisabled
		}
		if ka, kb := paceKey(a.PaceDays), paceKey(b.PaceDays); ka != kb {
			return ka < kb
		}
		if a.PaceUnknown != b.PaceUnknown {
			return !a.PaceUnknown
		}
		if a.HasUnknown != b.HasUnknown {
			return !a.HasUnknown
		}
		if a.TotalETADays != b.TotalETADays {
			return a.TotalETADays < b.TotalETADays
		}
		return len(a.Steps) < len(b.Steps)
	})
	if len(res.Paths) > maxPaths {
		res.Paths = res.Paths[:maxPaths]
	}

	// No path at all → suggest the best inbound sources for the target so
	// the user can see which trackers could eventually lead there.
	if len(res.Paths) == 0 {
		inbound := append([]Route(nil), d.To(target)...)
		sort.Slice(inbound, func(i, j int) bool {
			di, dj := inbound[i].Days, inbound[j].Days
			if di < 0 {
				di = math.MaxInt32
			}
			if dj < 0 {
				dj = math.MaxInt32
			}
			return di < dj
		})
		for _, r := range inbound {
			if !r.Active {
				continue
			}
			res.Suggestions = append(res.Suggestions, Suggestion{
				Name: r.From, Days: r.Days, Reqs: r.Reqs, Updated: r.Updated,
			})
			if len(res.Suggestions) >= 5 {
				break
			}
		}
	}
	return res
}

// ReadyTargets returns every target for which the user currently meets ALL
// listed requirements on at least one active DIRECT route (first hop, live
// stats — the same evaluation the paths view runs). Community data: meeting
// the listed requirements never guarantees an invite.
func ReadyTargets(d *Data, users []UserTracker,
	groupsFor func(pathwayName string) []defs.GroupDef,
	inviteReqsFor func(pathwayName string) *defs.InviteReqs) map[string]bool {
	out := map[string]bool{}
	for _, u := range users {
		for _, r := range d.From(u.PathwayName) {
			if !r.Active || out[r.To] || r.To == u.PathwayName {
				continue
			}
			step := evalStep(r, u, true, d, groupsFor, inviteReqsFor)
			// Zero known ETA with nothing unknown ⇒ every requirement met
			// (unmet controllable stats set HasUnknown; unmet age sets ETADays).
			if step.ETADays == 0 && !step.HasUnknown {
				out[r.To] = true
			}
		}
	}
	return out
}

// DirectRoutesFrom evaluates every ACTIVE direct invite route leaving one of
// the user's trackers against live stats — the Tracker Detail page's
// "pathways from here" list. Routes to targets the user already has are
// skipped. Results are sorted: fully-met routes first, then by known ETA.
func DirectRoutesFrom(d *Data, u UserTracker, owned map[string]bool,
	groupsFor func(pathwayName string) []defs.GroupDef,
	inviteReqsFor func(pathwayName string) *defs.InviteReqs) []Step {
	var out []Step
	for _, r := range d.From(u.PathwayName) {
		if !r.Active || owned[r.To] {
			continue
		}
		out = append(out, evalStep(r, u, true, d, groupsFor, inviteReqsFor))
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		aMet := a.ETADays == 0 && !a.HasUnknown
		bMet := b.ETADays == 0 && !b.HasUnknown
		if aMet != bMet {
			return aMet
		}
		if ka, kb := paceKey(a.PaceDays), paceKey(b.PaceDays); ka != kb {
			return ka < kb
		}
		if a.PaceUnknown != b.PaceUnknown {
			return !a.PaceUnknown
		}
		if a.HasUnknown != b.HasUnknown {
			return !a.HasUnknown
		}
		if a.ETADays != b.ETADays {
			return a.ETADays < b.ETADays
		}
		return a.To < b.To
	})
	return out
}

func buildPath(u UserTracker, steps []Step) Path {
	p := Path{
		StartTrackerID: u.TrackerID, StartName: u.PathwayName,
		Steps: steps, StartDisabled: u.Disabled,
	}
	for _, s := range steps {
		p.TotalETADays += s.ETADays // known component always accumulates
		if s.HasUnknown {
			p.HasUnknown = true
		}
		if s.PaceDays < 0 || p.PaceDays < 0 {
			p.PaceDays = -1
		} else {
			p.PaceDays += s.PaceDays
		}
		p.PaceUnknown = p.PaceUnknown || s.PaceUnknown
	}
	if p.StartDisabled {
		p.PaceDays = -1
	}
	return p
}

// PaceHorizonDays is as far ahead as a pace estimate goes, as the progression
// coach's does: a trend projected years out (an upload that takes 17 years at
// this month's rate) says nothing useful, and would bury the routes that can
// be estimated behind a number nobody believes.
const PaceHorizonDays = 2 * 365

// paceKey orders by pace estimate, those with none after every one with one.
func paceKey(days float64) float64 {
	if days < 0 {
		return math.Inf(1)
	}
	return days
}

// firstHopPace is a first hop's pace estimate (see Step.PaceDays).
func firstHopPace(rows []ReqProgress) (float64, bool) {
	days, unknown, over, ok := paceOf(rows)
	if !ok || over {
		return -1, true
	}
	return days, unknown
}

// paceOf is how long rows take to be met at the account's recent pace: the
// longest wait among the unmet ones, from account age (exact) and each
// projectable stat (its recent daily rate). unknown: some unmet row can't be
// projected. over: a stat's projection runs past PaceHorizonDays, so these
// rows have no estimate. The horizon is applied to each stat, before any
// either/or is decided: an account age that still needs three years is three
// years, exactly, but it can't lend that to a stat beside it. ok is false
// when an unmet account age can't be measured (join date unknown): without
// the one wait that can't be shortened, no number is honest.
func paceOf(rows []ReqProgress) (days float64, unknown, over, ok bool) {
	for _, r := range rows {
		if r.Met {
			unknown = unknown || r.Approx // met only by a stand-in stat
			continue
		}
		d, u, o, k := 0.0, true, false, true
		switch {
		case len(r.Classes) > 0:
			d, u, o, k = classPace(r.Classes)
		case len(r.AnyOf) > 0:
			d, u, o, k = bestPace(r.AnyOf)
		case r.Kind == "age":
			if r.ETADays < 0 {
				k = false
			} else {
				d, u = r.ETADays, false
			}
		case r.ETADays > PaceHorizonDays:
			o = true
		case r.ETADays >= 0:
			d, u = r.ETADays, r.HasUnknown
		}
		if !k {
			return 0, true, false, false
		}
		days = math.Max(days, d)
		unknown = unknown || u
		over = over || o
	}
	return days, unknown, over, true
}

// bestPace is the pace of "one of these sets": one within the horizon before
// one past it, then one fully known before a floor, then the fastest — the
// same rule classProgress and anyOfProgress use for the age floor.
func bestPace(sets [][]ReqProgress) (days float64, unknown, over, ok bool) {
	for _, rows := range sets {
		d, u, o, k := paceOf(rows)
		if !k {
			continue
		}
		better := !ok ||
			(o != over && !o) ||
			(o == over && u != unknown && !u) ||
			(o == over && u == unknown && d < days)
		if better {
			days, unknown, over, ok = d, u, o, true
		}
	}
	if !ok {
		return 0, true, false, false
	}
	return days, unknown, over, true
}

// classPace is the pace of "reach one of these ranks": each rank's own
// requirements, plus the best of its either/or sets. A rank held or reached
// takes nothing; one still to be bought can't be timed, so it makes the time
// a floor, whether its targets are met or not.
func classPace(classes []ClassEval) (float64, bool, bool, bool) {
	sets := make([][]ReqProgress, 0, len(classes))
	for _, ce := range classes {
		switch {
		case ce.Met:
			sets = append(sets, nil)
		case ce.Buy:
			sets = append(sets, []ReqProgress{{ETADays: -1}})
		default:
			rows := append([]ReqProgress(nil), ce.Reqs...)
			if len(ce.AnyOf) > 0 {
				rows = append(rows, ReqProgress{AnyOf: ce.AnyOf})
			}
			if ce.bought {
				rows = append(rows, ReqProgress{ETADays: -1})
			}
			sets = append(sets, rows)
		}
	}
	return bestPace(sets)
}

// ─────────────────────────────────────────────────────────────────────────────
// Step evaluation
// ─────────────────────────────────────────────────────────────────────────────

// checkNote is the note on a requirement only the tracker can answer.
const checkNote = "not a stat Yata can measure — check this one on the tracker"

const plusNote = `"+" means this class or higher — official invites can carry extra requirements beyond the class itself`

// evalStep evaluates one route for a user tracker. It is the single choke
// point for FindPaths, DirectRoutesFrom and ReadyTargets, so the disabled
// override below applies everywhere at once.
func evalStep(r Route, u UserTracker, firstHop bool, d *Data,
	groupsFor func(string) []defs.GroupDef,
	inviteReqsFor func(string) *defs.InviteReqs) Step {
	step := evalRouteReqs(r, u, firstHop, d, groupsFor, inviteReqsFor)
	// A disabled tracker's stats never refresh, so nothing here is
	// confirmable — not even a route that lists no requirements at all.
	// Forcing the flag keeps it out of ReadyTargets (which tests
	// ETADays == 0 && !HasUnknown) and off the digest, and makes the UI show
	// "Timeline unknown" instead of a confident "Ready now".
	if u.Disabled {
		step.HasUnknown = true
		step.PaceDays, step.PaceUnknown = -1, true
	}
	return step
}

func evalRouteReqs(r Route, u UserTracker, firstHop bool, d *Data,
	groupsFor func(string) []defs.GroupDef,
	inviteReqsFor func(string) *defs.InviteReqs) Step {
	step := Step{
		From: r.From, To: r.To, Days: r.Days, ReqsRaw: r.Reqs,
		Updated: r.Updated, Estimated: !firstHop,
	}
	reqs := d.parsedReqs(r.Reqs)

	// Def-level invite requirements of the FROM tracker (e.g. MAM's
	// class-independent "Power User + 1 TB + 2.0 ratio + 6 months") AUGMENT
	// the community data.
	if ir := inviteReqsFor(r.From); ir != nil {
		reqs = mergeInviteReqs(reqs, inviteReqTokens(ir), groupsFor(r.From))
		step.DefNote = ir.Note
	}

	if !firstHop {
		// Beyond the first hop there are no live stats: estimate from the
		// community data — account-age requirement plus, when a class is
		// required, the tracker's typical invite-unlock time.
		eta := float64(0)
		if r.Days > 0 {
			eta = float64(r.Days)
		}
		unknown := false
		for _, q := range reqs {
			switch q.Kind {
			case "age":
				eta = math.Max(eta, float64(q.Days))
				step.Reqs = append(step.Reqs, ReqProgress{Label: q.Raw, Kind: "age", ETADays: float64(q.Days)})
				continue
			case "class":
				// Class progress on a tracker the user isn't on yet can't be
				// measured — the typical invite-unlock time is a floor, and the
				// real class requirements may push it longer (the "+").
				if uc, ok := d.Unlocks[r.From]; ok && uc.Days > 0 {
					eta = math.Max(eta, float64(uc.Days))
				}
				unknown = true
				note := ""
				if q.Plus {
					note = plusNote
				}
				step.Reqs = append(step.Reqs, ReqProgress{Label: q.Raw, ETADays: -1, Note: note})
				continue
			case "invite_forum":
				// The forum's own rules are unknown here, as a class would be:
				// the typical invite-unlock time is the only floor there is.
				if uc, ok := d.Unlocks[r.From]; ok && uc.Days > 0 {
					eta = math.Max(eta, float64(uc.Days))
				}
				unknown = true
				step.Reqs = append(step.Reqs, ReqProgress{Label: q.Raw, ETADays: -1})
				continue
			case "none":
				step.Reqs = append(step.Reqs, ReqProgress{Label: q.Raw, Met: true})
				continue
			}
			// Any other requirement (upload, ratio, …) is controllable and
			// can't be checked on a tracker the user isn't on — floor only.
			unknown = true
			step.Reqs = append(step.Reqs, ReqProgress{Label: q.Raw, ETADays: -1})
		}
		step.ETADays = eta
		step.HasUnknown = unknown
		step.PaceDays, step.PaceUnknown = eta, unknown
		return step
	}

	// First hop — evaluate every requirement against live stats.
	// Classes are evaluated FIRST so route-level requirements that the class
	// itself already demands can be dropped as duplicates (e.g.
	// "Oceanus+, 1 year" where Oceanus requires 1 year of account age).
	var classRows, otherRows []ReqProgress
	ageNeed := 0.0
	if r.Days > 0 {
		ageNeed = float64(r.Days) // the route's own account-age floor
	}

	for _, q := range reqs {
		switch q.Kind {
		case "none":
			otherRows = append(otherRows, ReqProgress{Label: "No requirement", Met: true})
		case "age":
			ageNeed = math.Max(ageNeed, float64(q.Days))
		case "class":
			classRows = append(classRows, classProgress(q, u, groupsFor))
		case "any_of":
			otherRows = append(otherRows, anyOfProgress(q, u, groupsFor))
		case "ratio", "uploaded", "downloaded", "seed_size", "uploads", "adoptions", "bonus", "seedtime":
			if q.Approx == "" && classCovers(classRows, q.Kind, q.Value) {
				continue // every required class alternative already demands this
			}
			otherRows = append(otherRows, statProgress(q, u))
		case "invite_forum":
			// Only reached when the FROM tracker's def has no invite rules —
			// with rules, mergeInviteReqs has already replaced it by them.
			otherRows = append(otherRows, ReqProgress{
				Label: q.Raw, ETADays: -1, Unavail: "text",
				Note: "Yata doesn't know what this tracker's invite forum requires — check on the tracker",
			})
		default: // unknown token — preserve verbatim
			otherRows = append(otherRows, ReqProgress{
				Label: q.Raw, ETADays: -1, Unavail: "text",
				Note: checkNote,
			})
		}
	}
	// Note: stat tokens can precede class tokens in the text, so re-check
	// coverage after all classes are known.
	if len(classRows) > 0 {
		filtered := otherRows[:0]
		for _, row := range otherRows {
			if row.Kind != "" && row.Kind != "age" && !row.Approx && classCovers(classRows, row.Kind, row.Need) {
				continue
			}
			filtered = append(filtered, row)
		}
		otherRows = filtered
	}
	if ageNeed > 0 && !classCovers(classRows, "age", ageNeed) {
		otherRows = append(otherRows, ageProgress(ageNeed, u.Stats.AgeDays))
	}

	step.Reqs = append(classRows, otherRows...)

	// Step ETA is the account-age minimum only. Class rows already carry an
	// age-only ETA (see evalGroupReqs); standalone age rows contribute their
	// exact remaining time. Every other unmet requirement is controllable —
	// it sets the "+" floor flag but never the numeric minimum.
	var eta float64
	unknown := false
	for _, p := range step.Reqs {
		if p.Met {
			if p.Approx {
				unknown = true // met only by a stand-in stat: a guide, not a certainty
			}
			continue
		}
		isAge := p.Kind == "age"
		isClass := len(p.Classes) > 0
		isAnyOf := len(p.AnyOf) > 0 // ETA/HasUnknown already reduced to the best alternative
		if isAge || isClass || isAnyOf {
			if p.ETADays > 0 {
				eta = math.Max(eta, p.ETADays)
			}
			if p.ETADays < 0 || p.HasUnknown {
				unknown = true
			}
		} else {
			unknown = true // controllable / unprojectable stat → floor only
		}
	}
	step.ETADays = eta
	step.HasUnknown = unknown
	step.PaceDays, step.PaceUnknown = firstHopPace(step.Reqs)
	return step
}

// fmtStat formats a stat value for the progress bar labels.
// finiteStat makes a stat safe to put in a JSON response.
//
// A ratio of "Infinity" is a real value Yata produces on purpose — it is what
// an account with uploads and no downloads has, and strconv parses the string
// straight to +Inf. encoding/json REFUSES to marshal ±Inf and NaN, and the
// failure lands mid-response: the header has already gone out, so the client
// gets 200 with an empty body and no error anywhere. That was issue #40 —
// "Could not load paths", on the one tracker whose ratio was infinite.
//
// The value is clamped only where it is SERIALISED. Comparisons keep the real
// +Inf, so an infinite ratio still satisfies every ratio requirement, and
// HaveText still renders it as ∞.
func finiteStat(v float64) float64 {
	if math.IsInf(v, 1) {
		return math.MaxFloat64
	}
	if math.IsInf(v, -1) || math.IsNaN(v) {
		return -1 // the "unknown" sentinel used throughout this package
	}
	return v
}

func fmtStat(kind string, v float64) string {
	if v < 0 {
		return "?"
	}
	if math.IsInf(v, 1) {
		return "∞" // matches how an infinite ratio reads everywhere else
	}
	switch kind {
	case "uploaded", "real_uploaded", "downloaded", "total_transfer", "seed_size":
		return parse.BytesToSize(int64(v * 1024 * 1024 * 1024))
	case "ratio":
		return strconv.FormatFloat(v, 'f', 2, 64)
	case "seedtime", "total_seedtime":
		return fmtDays(v / 86400)
	case "age":
		return fmtDays(v)
	default: // uploads, bonus
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
}

func ageProgress(needDays, haveDays float64) ReqProgress {
	p := ReqProgress{
		Label: "Account age " + fmtDays(needDays),
		Kind:  "age", Have: haveDays, Need: needDays,
		HaveText: fmtStat("age", haveDays), NeedText: fmtStat("age", needDays),
	}
	if haveDays < 0 {
		p.ETADays = -1
		p.Note = "join date unknown"
		return p
	}
	if haveDays >= needDays {
		p.Met = true
		return p
	}
	p.ETADays = needDays - haveDays
	return p
}

func statProgress(q Req, u UserTracker) ReqProgress {
	have, rate := -1.0, 0.0
	switch q.Kind {
	case "ratio":
		have = u.Stats.Ratio
	case "uploaded":
		have, rate = u.Stats.UploadedGiB, u.Rates.UploadGiB
	case "real_uploaded":
		have = u.Stats.RealUploadedGiB // no history, so no rate to project from
	case "downloaded":
		have, rate = u.Stats.DownloadedGiB, u.Rates.DownloadGiB
	case "total_transfer":
		if u.Stats.UploadedGiB >= 0 && u.Stats.DownloadedGiB >= 0 {
			have = u.Stats.UploadedGiB + u.Stats.DownloadedGiB
		}
		rate = u.Rates.TotalTransferGiB
	case "seed_size":
		have, rate = u.Stats.SeedSizeGiB, u.Rates.SeedSizeGiB
	case "uploads":
		have = u.Stats.Uploads
	case "adoptions":
		have = u.Stats.Adoptions
	case "bonus":
		have, rate = u.Stats.BonusPoints, u.Rates.Bonus
	case "seedtime":
		have = u.Stats.AvgSeedSec
	case "total_seedtime":
		have = u.Stats.TotalSeedSec
	case "count":
		if v, ok := u.Stats.Counts[q.Field]; ok {
			have = v
		}
	}
	p := ReqProgress{
		Label: q.Raw,
		Kind:  q.Kind, Have: finiteStat(have), Need: finiteStat(q.Value),
		HaveText: fmtStat(q.Kind, have), NeedText: fmtStat(q.Kind, q.Value),
	}
	if q.Approx != "" {
		p.Label += "*"
		p.Approx = true
		p.Note = "a guide: Yata counts all your uploads, and the route counts " + q.Approx + " uploads"
	}
	if have < 0 {
		p.ETADays = -1
		p.Unavail = "stat"
		p.Note = "this tracker doesn't report this stat (a zero is often just omitted), so progress can't be tracked — the requirement still applies"
		return p
	}
	if have >= q.Value {
		if q.Kind == "seedtime" && u.Stats.AvgSeedEstimated {
			p.ETADays = -1
			p.Note = "estimated from your torrent client, which usually reads high — check the tracker"
			return p
		}
		p.Met = true
		return p
	}
	switch q.Kind {
	case "seedtime":
		// Average seedtime grows at most ~1 day per day if everything keeps
		// seeding — a rough optimistic floor.
		p.ETADays = (q.Value - have) / 86400
		p.Note = "approximate — assumes everything keeps seeding"
		if u.Stats.AvgSeedEstimated {
			// qui's estimate reads high: the real wait is longer.
			p.HasUnknown = true
			p.Note = "estimated from your torrent client, which usually reads high — it may take longer"
		}
	case "ratio", "uploads", "adoptions", "total_seedtime", "count":
		p.ETADays = -1 // progress is visible on the bar; no rate to project a date
	default:
		if rate > 0.01 {
			p.ETADays = (q.Value - have) / rate
			p.Note = "at your recent daily rate"
		} else {
			p.ETADays = -1
			p.Note = "no recent growth to project from"
		}
	}
	return p
}

// anyOfProgress evaluates an "A or B and C" requirement: every alternative
// gets its own full row breakdown and the requirement is met as soon as ANY
// ONE alternative is met in full. The headline ETA is the fastest alternative
// that can be estimated end-to-end; if none can, the cheapest floor across
// alternatives is still a real lower bound (with HasUnknown set, so it shows
// as "N+"). Same rule as everywhere else in this file: only account age
// contributes a number — every other unmet requirement is controllable and
// only flags that the true wait may be longer.
func anyOfProgress(q Req, u UserTracker, groupsFor func(string) []defs.GroupDef) ReqProgress {
	p := ReqProgress{Label: q.Raw, Kind: "any_of", ETADays: -1}
	if len(q.AnyOf) == 0 {
		return p
	}
	best, floor := math.Inf(1), math.Inf(1)
	bestKnown, metExactly := false, false
	for _, set := range q.AnyOf {
		var rows []ReqProgress
		eta := 0.0
		unknown, met, approx := false, true, false
		for _, atom := range set {
			var row ReqProgress
			switch atom.Kind {
			case "class":
				row = classProgress(atom, u, groupsFor)
				row.Label = "Reach " + row.Label
			case "age":
				row = ageProgress(float64(atom.Days), u.Stats.AgeDays)
			default:
				row = statProgress(atom, u)
			}
			rows = append(rows, row)
			if row.Met {
				approx = approx || row.Approx
				continue
			}
			met = false
			switch {
			case row.Kind == "age" && row.ETADays >= 0:
				eta = math.Max(eta, row.ETADays)
			case len(row.Classes) > 0:
				// A rank's ETA is the account age it still needs — a real
				// floor for this alternative, as it is outside one.
				if row.ETADays > 0 {
					eta = math.Max(eta, row.ETADays)
				}
				if row.ETADays < 0 || row.HasUnknown {
					unknown = true
				}
			default:
				unknown = true
			}
		}
		p.AnyOf = append(p.AnyOf, rows)
		if met {
			p.Met = true
			metExactly = metExactly || !approx
			continue // keep going so every alternative still renders
		}
		if !unknown && eta < best {
			best, bestKnown = eta, true
		}
		if eta < floor {
			floor = eta
		}
	}
	if p.Met {
		p.ETADays = 0
		p.Approx = !metExactly // every met alternative leans on a stand-in stat
		return p
	}
	if bestKnown {
		p.ETADays = best
		return p
	}
	p.ETADays = floor
	p.HasUnknown = true
	return p
}

// classProgress evaluates "reach class X (or Y…)" against the source
// tracker's def groups. Every listed alternative gets a full requirement
// breakdown (Classes) so the UI can render progress bars; the fastest
// estimable alternative drives the ETA.
func classProgress(q Req, u UserTracker, groupsFor func(string) []defs.GroupDef) ReqProgress {
	p := ReqProgress{Label: q.Raw}
	if q.Plus {
		p.Note = plusNote
	}
	groups := groupsFor(u.PathwayName)
	unavail := ReqProgress{
		Label: p.Label, Note: p.Note, ETADays: -1, Unavail: "class",
	}
	if unavail.Note == "" {
		unavail.Note = "Yata has no group requirements for this tracker, so progress toward this class can't be shown"
	}
	if len(groups) == 0 {
		return unavail
	}
	for _, want := range q.Classes {
		for _, g := range groups {
			if strings.EqualFold(g.Name, want) {
				p.Classes = append(p.Classes, heldClass(evalClass(g, u), g, u, groups))
			}
		}
	}
	if len(p.Classes) == 0 {
		// Not on the ladder: an abbreviation, or text that isn't a rank at all.
		unavail.Unavail = "text"
		if !q.Plus {
			unavail.Note = checkNote
		}
		return unavail
	}
	// Fastest fully-estimable alternative wins; if none, the cheapest FLOOR
	// across alternatives is still a meaningful lower bound (e.g. "Titan in
	// 2 years, 1.9y of account age left" → 1.9y+ even when other stats
	// can't be projected).
	best, floor := math.Inf(1), math.Inf(1)
	bestIdx := -1
	for i, ce := range p.Classes {
		if !ce.HasUnknown && ce.ETADays < best {
			best = ce.ETADays
			bestIdx = i
		}
		if ce.ETADays < floor {
			floor = ce.ETADays
		}
	}
	if bestIdx >= 0 {
		if len(p.Classes) > 1 {
			p.Classes[bestIdx].Fastest = true
		}
		if best <= 0 {
			p.Met = true
			return p
		}
		p.ETADays = best
		return p
	}
	p.ETADays = floor
	p.HasUnknown = true
	return p
}

// evalClass builds the full requirement breakdown for one group:
// base requirements (all must be met) plus any_of alternatives (one must).
func evalClass(g defs.GroupDef, u UserTracker) ClassEval {
	rows, eta, unknown := evalGroupReqs(g.Requirements, u)
	ce := ClassEval{Name: g.Name, Reqs: rows}
	if len(g.Requirements.AnyOf) > 0 {
		best, floorMin := math.Inf(1), math.Inf(1)
		altKnown := false
		for _, alt := range g.Requirements.AnyOf {
			aRows, aEta, aUnk := evalGroupReqs(alt, u)
			ce.AnyOf = append(ce.AnyOf, aRows)
			if !aUnk && aEta < best {
				best = aEta
				altKnown = true
			}
			if aEta < floorMin {
				floorMin = aEta // aEta is already the known floor of that alt
			}
		}
		if altKnown {
			eta = math.Max(eta, best)
		} else {
			eta = math.Max(eta, floorMin)
			unknown = true
		}
	}
	ce.ETADays = eta
	ce.HasUnknown = unknown
	ce.Met = !unknown && eta == 0
	return ce
}

// heldClass corrects a rank judged by its targets with the rank the account
// holds. A rank once reached stays reached when the stats drop or the points
// are spent, and one that has to be bought isn't reached by its targets alone.
//
// Where holding it is what meets the requirement, the target rows go: they
// aren't met, and classCovers must not let them stand in for a stat the route
// asks for itself.
func heldClass(ce ClassEval, g defs.GroupDef, u UserTracker, groups []defs.GroupDef) ClassEval {
	holds, known := defs.HoldsRank(groups, u.Stats.Group, g.Name)
	switch {
	case holds && !ce.Met:
		return ClassEval{Name: ce.Name, Met: true, Held: true, Reqs: []ReqProgress{}}
	case known && !holds && ce.Met && g.Bought:
		ce.Met, ce.Buy, ce.HasUnknown = false, true, true
	}
	ce.bought = g.Bought && !holds
	return ce
}

// evalGroupReqs evaluates the flat (non-any_of) fields of a requirement set,
// returning the display rows plus the combined ETA / unknown flag.
func evalGroupReqs(req defs.GroupRequirements, u UserTracker) ([]ReqProgress, float64, bool) {
	if req.Description != "" {
		return []ReqProgress{{
			Label: req.Description, ETADays: -1, Unavail: "text",
			Note: "not stat-based — check this one on the tracker",
		}}, 0, true
	}
	rows := []ReqProgress{} // never nil: the page lists it as it comes
	var eta float64
	unknown := false
	// The numeric ETA is driven ONLY by account age — the one stat a user
	// cannot speed up by working harder. Every OTHER unmet requirement
	// (upload, seed size, ratio, …) is controllable: it never extends the
	// numeric minimum, it only flags that the real time may be longer (the
	// "+"). Each requirement still carries its own per-stat ETADays for the
	// progress-bar chip inside; that is display-only and never aggregated.
	add := func(p ReqProgress) {
		rows = append(rows, p)
		if p.Met {
			return
		}
		if p.Kind == "age" && p.ETADays >= 0 {
			if p.ETADays > eta {
				eta = p.ETADays
			}
		} else {
			unknown = true // controllable or unprojectable → floor only
		}
	}
	if req.MinUploaded != "" {
		add(statProgress(Req{Kind: "uploaded", Value: parseSizeGiB(req.MinUploaded), Raw: "Upload " + req.MinUploaded}, u))
	}
	if req.MinRealUploaded != "" {
		add(statProgress(Req{Kind: "real_uploaded", Value: parseSizeGiB(req.MinRealUploaded), Raw: "Real upload " + req.MinRealUploaded}, u))
	}
	if req.MinDownloaded != "" {
		add(statProgress(Req{Kind: "downloaded", Value: parseSizeGiB(req.MinDownloaded), Raw: "Download " + req.MinDownloaded}, u))
	}
	if req.MinTotalTransfer != "" {
		add(statProgress(Req{Kind: "total_transfer", Value: parseSizeGiB(req.MinTotalTransfer), Raw: "Upload + download " + req.MinTotalTransfer}, u))
	}
	if req.MinSeedSize != "" {
		add(statProgress(Req{Kind: "seed_size", Value: parseSizeGiB(req.MinSeedSize), Raw: "Seed size " + req.MinSeedSize}, u))
	}
	if req.MinRatio > 0 {
		add(statProgress(Req{Kind: "ratio", Value: req.MinRatio, Raw: "Ratio ≥ " + strconv.FormatFloat(req.MinRatio, 'f', -1, 64)}, u))
	}
	// Seed times read every unit ("2D 7h 33m 20s"), as the dashboard's targets do.
	if sec := parse.SeedTimeToSeconds(req.MinSeedtime); sec != nil {
		add(statProgress(Req{Kind: "seedtime", Value: *sec, Raw: "Avg seedtime " + req.MinSeedtime}, u))
	}
	if sec := parse.SeedTimeToSeconds(req.MinTotalSeedtime); sec != nil {
		add(statProgress(Req{Kind: "total_seedtime", Value: *sec, Raw: "Total seed time " + req.MinTotalSeedtime}, u))
	}
	if req.MinUploads > 0 {
		add(statProgress(Req{Kind: "uploads", Value: float64(req.MinUploads), Raw: "Uploads: " + strconv.Itoa(req.MinUploads)}, u))
	}
	// Measured where the tracker reports monthly_uploads, unknown elsewhere.
	if req.MinMonthlyUploads > 0 {
		add(statProgress(Req{Kind: "count", Field: "monthly_uploads", Value: float64(req.MinMonthlyUploads), Raw: "Uploads this month: " + strconv.Itoa(req.MinMonthlyUploads)}, u))
	}
	if req.MinAdoptions > 0 {
		add(statProgress(Req{Kind: "adoptions", Value: float64(req.MinAdoptions), Raw: "Adoptions: " + strconv.Itoa(req.MinAdoptions)}, u))
	}
	if req.MinBonusPoints > 0 {
		add(statProgress(Req{Kind: "bonus", Value: float64(req.MinBonusPoints), Raw: "Bonus points: " + strconv.Itoa(req.MinBonusPoints)}, u))
	}
	for _, mc := range req.MinCounts {
		if mc.Field != "" && mc.Count > 0 {
			add(statProgress(Req{Kind: "count", Field: mc.Field, Value: float64(mc.Count), Raw: countLabel(mc) + ": " + strconv.Itoa(mc.Count)}, u))
		}
	}
	if req.MinAge != "" {
		if days, k := ParseDurationDays(req.MinAge); k {
			add(ageProgress(days, u.Stats.AgeDays))
		}
	}
	return rows, eta, unknown
}

// countLabel names a min_counts entry: its own label, or its field's words.
func countLabel(mc defs.MinCountReq) string {
	if mc.Label != "" {
		return mc.Label
	}
	words := strings.ReplaceAll(mc.Field, "_", " ")
	return strings.ToUpper(words[:1]) + words[1:]
}

// inviteReqTokens converts a def's invite requirements into the same Req
// tokens the community-text parser produces, so both evaluate through one
// code path (live stats on the first hop, estimate floors on later hops).
func inviteReqTokens(ir *defs.InviteReqs) []Req {
	var out []Req
	if ir.MinClass != "" {
		out = append(out, Req{Kind: "class", Classes: []string{ir.MinClass}, Raw: ir.MinClass})
	}
	if len(ir.MinClassAnyOf) > 0 {
		// One token with every alternative — the same shape the community
		// parser produces for "Whale or Sailboat", so class evaluation,
		// dedupe and display all take the existing path.
		out = append(out, Req{
			Kind:    "class",
			Classes: append([]string(nil), ir.MinClassAnyOf...),
			Raw:     strings.Join(ir.MinClassAnyOf, " or "),
		})
	}
	if ir.MinUploaded != "" {
		out = append(out, Req{Kind: "uploaded", Value: parseSizeGiB(ir.MinUploaded), Raw: "Upload " + ir.MinUploaded})
	}
	if ir.MinDownloaded != "" {
		out = append(out, Req{Kind: "downloaded", Value: parseSizeGiB(ir.MinDownloaded), Raw: "Download " + ir.MinDownloaded})
	}
	if ir.MinTotalTransfer != "" {
		out = append(out, Req{Kind: "total_transfer", Value: parseSizeGiB(ir.MinTotalTransfer), Raw: "Upload + download " + ir.MinTotalTransfer})
	}
	if ir.MinRatio > 0 {
		out = append(out, Req{Kind: "ratio", Value: ir.MinRatio, Raw: "Ratio ≥ " + strconv.FormatFloat(ir.MinRatio, 'f', -1, 64)})
	}
	if ir.MinSeedSize != "" {
		out = append(out, Req{Kind: "seed_size", Value: parseSizeGiB(ir.MinSeedSize), Raw: "Seed size " + ir.MinSeedSize})
	}
	if sec := parse.SeedTimeToSeconds(ir.MinSeedtime); sec != nil {
		out = append(out, Req{Kind: "seedtime", Value: *sec, Raw: "Avg seedtime " + ir.MinSeedtime})
	}
	if ir.MinUploads > 0 {
		out = append(out, Req{Kind: "uploads", Value: float64(ir.MinUploads), Raw: "Uploads: " + strconv.Itoa(ir.MinUploads)})
	}
	if ir.MinAdoptions > 0 {
		out = append(out, Req{Kind: "adoptions", Value: float64(ir.MinAdoptions), Raw: "Adoptions: " + strconv.Itoa(ir.MinAdoptions)})
	}
	if ir.MinBonusPoints > 0 {
		out = append(out, Req{Kind: "bonus", Value: float64(ir.MinBonusPoints), Raw: "Bonus points: " + strconv.Itoa(ir.MinBonusPoints)})
	}
	if ir.MinAge != "" {
		if days, ok := ParseDurationDays(ir.MinAge); ok {
			out = append(out, Req{Kind: "age", Days: int(days), Raw: "Account age " + ir.MinAge})
		}
	}
	return out
}

// mergeInviteReqs folds a tracker's def-level invite requirements into the
// community route tokens. Both sources routinely state the SAME rule —
// seedpool's route text says "SuperPool" and its def gates the invite forum
// on SuperPool — and appending them blindly rendered that requirement twice.
// A def token is dropped when the route text already demands at least as
// much; otherwise it is added, because it is real information the community
// data omits.
//
// The def rules can never simply be deleted to stop the doubling: they are
// what stops the many routes whose text is "No requirement" from reading as
// "ready now" for a user who hasn't reached the invite-forum class yet.
func mergeInviteReqs(community, def []Req, groups []defs.GroupDef) []Req {
	if len(def) == 0 {
		return community
	}
	// The def's rules ARE the invite forum's requirements, so a community
	// "Invite forum access" token is replaced by them, not listed beside.
	out := make([]Req, 0, len(community))
	for _, q := range community {
		if q.Kind != "invite_forum" {
			out = append(out, q)
		}
	}
	var added []Req
	for _, dq := range def {
		if dq.Kind == "class" && len(dq.Classes) > 0 {
			covered := false
			for _, q := range out {
				if (q.Kind == "class" && classImplies(q, dq, groups)) || anyOfImplies(q, dq, groups) {
					covered = true
					break
				}
			}
			if !covered {
				added = append(added, dq)
			}
			continue
		}
		// Stat and age tokens collapse to one row per kind at the strictest
		// threshold. The community token's wording is not worth preserving
		// over the def's: the route text is always shown verbatim above the
		// evaluated rows (Step.ReqsRaw), so nothing is lost.
		dup := false
		for i, q := range out {
			if q.Kind != dq.Kind {
				continue
			}
			if reqThreshold(dq) > reqThreshold(q) {
				out[i] = dq
			}
			dup = true
			break
		}
		if !dup {
			added = append(added, dq)
		}
	}
	if len(added) == 0 {
		return out
	}
	// The def demands something the route text doesn't list, so a community
	// "no requirement" contradicts it — drop it.
	kept := out[:0]
	for _, q := range out {
		if q.Kind != "none" {
			kept = append(kept, q)
		}
	}
	return append(kept, added...)
}

// classImplies reports whether the class requirement a ROUTE lists already
// guarantees the def's invite-forum requirement. Both sides may list
// alternatives and both are satisfied by ANY ONE of them, so this holds only
// when EVERY class that would satisfy the route also satisfies the def:
// "SuperPool" implies SuperPool, "Prometheus+" implies Prometheus, Aither's
// "Titan+" implies it by rank, and LST's "Whale or Sailboat" implies a def
// min_class_any_of of ["Sailboat", "Whale"].
//
// One route alternative that is lower or unranked makes it false — the route
// can be satisfied by that alternative alone, leaving the def requirement
// genuinely unmet and worth its own row (Aither's "Harmonia+", which sits
// below Prometheus).
func classImplies(have, want Req, groups []defs.GroupDef) bool {
	if len(have.Classes) == 0 || len(want.Classes) == 0 {
		return false
	}
	for _, alt := range have.Classes {
		if !satisfiesAny(alt, want.Classes, groups) {
			return false
		}
	}
	return true
}

// anyOfImplies is classImplies for an "A or B and C" route token: it holds
// when EVERY alternative demands a class that implies the def's — Aither's
// "Iapetus+/Gigantes+ and 200 personal uploads/Titan+ and 200 uploads" all sit
// above the Prometheus-or-Epimetheus invite forum.
func anyOfImplies(q, want Req, groups []defs.GroupDef) bool {
	if q.Kind != "any_of" || len(q.AnyOf) == 0 {
		return false
	}
	for _, set := range q.AnyOf {
		implied := false
		for _, atom := range set {
			if atom.Kind == "class" && classImplies(atom, want, groups) {
				implied = true
				break
			}
		}
		if !implied {
			return false
		}
	}
	return true
}

// satisfiesAny reports whether holding class `have` meets at least one of
// `wants` — by name, or by outranking it on the def's ascending ladder.
func satisfiesAny(have string, wants []string, groups []defs.GroupDef) bool {
	haveIdx := defs.LadderIndex(groups, have)
	for _, w := range wants {
		if strings.EqualFold(strings.TrimSpace(have), strings.TrimSpace(w)) {
			return true
		}
		if wi := defs.LadderIndex(groups, w); wi >= 0 && haveIdx > wi {
			return true
		}
	}
	return false
}

// reqThreshold is the comparable magnitude of a non-class token: age carries
// its number in Days, everything else in Value.
func reqThreshold(q Req) float64 {
	if q.Kind == "age" {
		return float64(q.Days)
	}
	return q.Value
}

// classCovers reports whether EVERY evaluated class alternative already
// demands at least `need` of the given stat kind — in that case a separate
// route-level requirement of the same kind is redundant and can be dropped
// (e.g. "Oceanus+, 1 year" where Oceanus itself requires 1 year of account
// age). One alternative lacking the requirement means the standalone row
// still carries information, so it stays.
func classCovers(classRows []ReqProgress, kind string, need float64) bool {
	any := false
	for _, c := range classRows {
		for _, ce := range c.Classes {
			any = true
			found := false
			for _, r := range ce.Reqs {
				if r.Kind == kind && r.Need >= need {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
	}
	return any
}

// parseSizeGiB converts "6 TiB" / "500 GiB" style strings to GiB.
func parseSizeGiB(s string) float64 {
	m := sizeRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return math.Inf(1) // unparseable → never met → unknown via rate check
	}
	n, _ := strconv.ParseFloat(m[1], 64)
	return sizeGiB(n, m[2])
}

// fmtDays renders a day count as a compact duration. Over a year it includes
// the residual months so 18 months reads "1y 6mo" — NOT "2y" (the old
// whole-year rounding turned 1.5 years into 2).
func fmtDays(d float64) string {
	days := int(d + 0.5)
	if days >= 365 {
		y := days / 365
		mo := int(float64(days-y*365)/30.44 + 0.5)
		if mo >= 12 {
			return strconv.Itoa(y+1) + "y"
		}
		if mo > 0 {
			return strconv.Itoa(y) + "y " + strconv.Itoa(mo) + "mo"
		}
		return strconv.Itoa(y) + "y"
	}
	if days >= 30 {
		return strconv.Itoa(int(float64(days)/30.44+0.5)) + "mo"
	}
	return strconv.Itoa(days) + "d"
}
