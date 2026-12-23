package defs

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defbundle"
	"github.com/Yata-Dash/Yata-Dash/internal/netguard"
)

// LoadIssue reports a definition file that failed to load. Bad user-supplied
// defs must never crash the app — they are skipped and surfaced via /api/defs.
type LoadIssue struct {
	File  string `json:"file"`
	Error string `json:"error"`
	// Warning marks an issue the def survived: it loaded, but something in it
	// was ignored. Errors mean the def was skipped entirely.
	Warning bool `json:"warning,omitempty"`
}

// OptOutEntry marks a tracker that has asked NOT to be supported by this
// app. Loaded from defs/optout.json — updated alongside def updates so
// users can see clearly that a tracker opted out, and adding it is blocked.
type OptOutEntry struct {
	Name string `json:"name"`
	// Host is the bare hostname matched against tracker URLs, e.g.
	// "sometracker.org" (also matches www. and any scheme).
	Host string `json:"host"`
	Date string `json:"date,omitempty"` // when they opted out
	Note string `json:"note,omitempty"` // optional public note
}

// Registry holds all loaded definitions and supports atomic reload.
type Registry struct {
	dir     string
	loading sync.Mutex // one Reload or Use at a time

	mu        sync.RWMutex
	published *defbundle.Bundle // laid over dir; nil = none (see Use)
	loaded
}

// loaded is what one pass over the definition files gave.
type loaded struct {
	types    map[string]TypeDef
	trackers map[string]TrackerDef
	order    []string // tracker keys in sorted order
	issues   []LoadIssue
	optout   []OptOutEntry
	routes   []byte

	// With a published bundle: ids are the defbundle.IDs of what each tracker
	// and type was read from, by path-like key; kept, held and needed name the
	// published files that weren't used (see Changes).
	ids                map[string]string
	kept, held, needed []string
	replaced           map[string]TypeDef // installed types a published one replaces
}

// Load creates a registry from the defs directory (expects types/ and
// trackers/ subdirectories).
func Load(dir string) (*Registry, error) {
	r := &Registry{dir: dir}
	if err := r.Reload(); err != nil {
		return nil, err
	}
	return r, nil
}

// Reload re-reads every definition file. The registry is swapped atomically:
// a failed reload leaves the previous state untouched.
func (r *Registry) Reload() error {
	r.loading.Lock()
	defer r.loading.Unlock()
	return r.use(r.Published())
}

// Use reloads with a published bundle laid over the installed files, from now
// on; nil means the installed files alone. The caller has checked that it isn't
// older than this Yata.
func (r *Registry) Use(b *defbundle.Bundle) error {
	r.loading.Lock()
	defer r.loading.Unlock()
	return r.use(b)
}

// use is Use, with loading held.
func (r *Registry) use(b *defbundle.Bundle) error {
	l, err := r.read(b)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.published, r.loaded = b, *l
	r.mu.Unlock()
	return nil
}

// Published is the bundle in use; nil when there is none.
func (r *Registry) Published() *defbundle.Bundle {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.published
}

// read loads the installed files with b laid over them.
func (r *Registry) read(b *defbundle.Bundle) (*loaded, error) {
	// Both folders must be there. Without this a wrong path or an empty volume
	// mount loads as a registry with nothing in it, and every tracker then
	// fails later for reasons that don't mention the definitions at all.
	for _, sub := range []string{"types", "trackers"} {
		p := filepath.Join(r.dir, sub)
		fi, err := os.Stat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("definitions folder %s has no %s directory", r.dir, sub)
		}
		if err != nil {
			return nil, fmt.Errorf("definitions folder %s: %w", r.dir, err)
		}
		if !fi.IsDir() {
			return nil, fmt.Errorf("definitions folder %s: %s is not a directory", r.dir, sub)
		}
	}
	// A type the user's own definitions only load with as installed stays that
	// way. Which those are shows once the trackers are read, so then it starts
	// over; each time round adds one.
	var l *loaded
	needed := map[string]bool{}
	for again := true; again; {
		l = &loaded{types: map[string]TypeDef{}, trackers: map[string]TrackerDef{}, ids: map[string]string{}, replaced: map[string]TypeDef{}}
		heldTypes, err := l.readTypes(r.dir, b, needed)
		if err != nil {
			return nil, err
		}
		needs, err := l.readTrackers(r.dir, b, heldTypes, needed)
		if err != nil {
			return nil, err
		}
		again = needs != ""
		needed[needs] = true
	}
	l.readOptOuts(r.dir, b)
	l.readRoutes(r.dir, b)

	l.order = make([]string, 0, len(l.trackers))
	for k := range l.trackers {
		l.order = append(l.order, k)
	}
	sort.Strings(l.order)
	return l, nil
}

func (l *loaded) fault(path string, err error) {
	l.issues = append(l.issues, LoadIssue{File: filepath.Base(path), Error: err.Error()})
}

func (l *loaded) warn(path string, warnings []string) {
	for _, w := range warnings {
		l.issues = append(l.issues, LoadIssue{File: filepath.Base(path), Error: w, Warning: true})
	}
}

// readTypes loads the types, and returns the keys of those published ones that
// aren't used: this Yata can't read them, or the installed one is needed.
func (l *loaded) readTypes(dir string, b *defbundle.Bundle, needed map[string]bool) (held map[string]bool, err error) {
	files, err := l.layer(dir, "types", b)
	if err != nil {
		return nil, err
	}
	held = map[string]bool{}
	var typeErrors []string
	for _, f := range files {
		td, warnings, err := parseType(f)
		if f.published && (err != nil || len(warnings) > 0) {
			held[td.Key] = true
			l.held = append(l.held, nameOr(td.Label, f.path))
			if f.installed == nil {
				continue
			}
			f = *f.installed
			td, warnings, err = parseType(f)
		}
		if f.published && f.installed != nil {
			if old, oldWarnings, oldErr := parseType(*f.installed); needed[old.Key] {
				held[td.Key] = true
				l.needed = append(l.needed, nameOr(td.Label, f.path))
				f, td, warnings, err = *f.installed, old, oldWarnings, oldErr
			} else if oldErr == nil {
				l.replaced[old.Key] = old
			}
		}
		if f.removed && err != nil {
			continue // nothing can use it
		}
		l.warn(f.path, warnings)
		if err != nil {
			l.fault(f.path, err)
			typeErrors = append(typeErrors, filepath.Base(f.path)+": "+err.Error())
			continue
		}
		if _, dup := l.types[td.Key]; dup {
			l.fault(f.path, fmt.Errorf("duplicate type key %q", td.Key))
			continue
		}
		l.types[td.Key] = td
		l.ids["types/"+td.Key] = defbundle.ID(f.data)
	}
	// Every tracker def names a type, so with none loaded nothing can work.
	if len(l.types) == 0 {
		if len(typeErrors) == 0 {
			return nil, fmt.Errorf("no type definitions (*.json) in %s", filepath.Join(dir, "types"))
		}
		return nil, fmt.Errorf("no type definition in %s could be loaded: %s",
			filepath.Join(dir, "types"), strings.Join(typeErrors, "; "))
	}
	return held, nil
}

// readTrackers loads the trackers. It stops at an installed one that only loads
// with the installed version of its type, and returns that type's key.
func (l *loaded) readTrackers(dir string, b *defbundle.Bundle, heldTypes, needed map[string]bool) (needs string, err error) {
	files, err := l.layer(dir, "trackers", b)
	if err != nil {
		return "", err
	}
	for _, f := range files {
		td, warnings, err := parseTracker(f, l.types)
		switch {
		case !f.published:
		case f.installed == nil && l.hasTracker(td):
			// The user made their own for a tracker published since.
			l.kept = append(l.kept, nameOr(td.Name, f.path))
			continue
		case err != nil || len(warnings) > 0 || heldTypes[td.Type]:
			if needed[td.Type] {
				l.needed = append(l.needed, nameOr(td.Name, f.path))
			} else {
				l.held = append(l.held, nameOr(td.Name, f.path))
			}
			if f.installed == nil {
				continue
			}
			f = *f.installed
			td, warnings, err = parseTracker(f, l.types)
		}
		if old, ok := l.replaced[td.Type]; ok && err != nil && !f.published {
			if _, _, oldErr := parseTracker(f, map[string]TypeDef{td.Type: old}); oldErr == nil {
				return td.Type, nil
			}
		}
		l.warn(f.path, warnings)
		if err != nil {
			l.fault(f.path, err)
			continue
		}
		if _, dup := l.trackers[td.Key]; dup {
			l.fault(f.path, fmt.Errorf("duplicate tracker key %q", td.Key))
			continue
		}
		l.trackers[td.Key] = td
		l.ids["trackers/"+td.Key] = defbundle.ID(f.data)
	}
	return "", nil
}

func parseType(f defFile) (td TypeDef, warnings []string, err error) {
	if f.err != nil {
		return td, nil, f.err
	}
	warn, err := decodeJSON(f.data, &td)
	if warn != "" {
		warnings = append(warnings, warn)
	}
	if err == nil {
		err = validateType(td)
	}
	// A tracker's own definition may send its key elsewhere, and an update says
	// so by name. From a platform it would move every tracker on it unseen.
	if err == nil && f.published && td.CustomAPI != nil && td.CustomAPI.BaseURL != "" {
		err = errors.New("custom_api.base_url belongs in the tracker's own definition")
	}
	if err != nil {
		return td, warnings, err
	}
	return td, append(warnings, typeWarnings(td)...), nil
}

func parseTracker(f defFile, types map[string]TypeDef) (td TrackerDef, warnings []string, err error) {
	if f.err != nil {
		return td, nil, f.err
	}
	warn, err := decodeJSON(f.data, &td)
	if warn != "" {
		warnings = append(warnings, warn)
	}
	if err == nil {
		err = validateTracker(td, types)
	}
	if err != nil {
		return td, warnings, err
	}
	// A warning, not a rejection: the def still loads, so the tracker does
	// not silently vanish from the picker, and the request is refused at
	// connect time regardless (fetch.DefBaseURLPolicy). What this adds is
	// visibility — the problem shows up in the Definitions list rather than
	// only as a failed fetch.
	if td.API != nil {
		if err := validateDefBaseURL(td.API.BaseURL); err != nil {
			warnings = append(warnings, err.Error())
		}
	}
	return td, append(warnings, trackerWarnings(td)...), nil
}

// OptOut returns the opt-out entry matching a tracker URL, whatever its port,
// if any.
func (r *Registry) OptOut(rawURL string) (OptOutEntry, bool) {
	host := strings.TrimPrefix(strings.TrimPrefix(normURL(rawURL), "https://"), "http://")
	host = strings.TrimPrefix(host, "www.")
	if i := strings.IndexByte(host, '/'); i >= 0 {
		host = host[:i]
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, e := range r.optout {
		h := strings.ToLower(strings.TrimPrefix(e.Host, "www."))
		if h != "" && (host == h || strings.HasSuffix(host, "."+h)) {
			return e, true
		}
	}
	return OptOutEntry{}, false
}

// OptOuts returns the full opt-out list.
func (r *Registry) OptOuts() []OptOutEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]OptOutEntry(nil), r.optout...)
}

// decodeJSON decodes a def file, returning a warning when the file parsed but
// something in it was ignored.
//
// Unknown fields must not reject a def written for a newer or older app
// version, so the decode retries tolerantly. But silently is the wrong way to
// tolerate them: a misspelled key ("filed_map") makes that whole section
// vanish, and the def then loads looking healthy while collecting nothing.
// The warning is surfaced as a load issue so a typo is visible at startup and
// in Settings instead of being discovered as missing stats weeks later.
func decodeJSON(data []byte, v any) (warning string, err error) {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if strictErr := dec.Decode(v); strictErr != nil {
		if err2 := json.Unmarshal(data, v); err2 != nil {
			return "", err2
		}
		// The file is valid JSON — the strict pass only objected to a field
		// this build doesn't know. Report it, keep the def.
		if msg := unknownFieldMessage(strictErr); msg != "" {
			return msg, nil
		}
	}
	return "", nil
}

// unknownFieldMessage turns encoding/json's strict-mode complaint into
// something actionable, and returns "" for any other decode failure (which
// the tolerant retry has already dealt with or re-raised).
func unknownFieldMessage(err error) string {
	msg := err.Error()
	const marker = "unknown field "
	i := strings.Index(msg, marker)
	if i < 0 {
		return ""
	}
	field := strings.TrimSpace(msg[i+len(marker):])
	return fmt.Sprintf("ignored unrecognised field %s — check the spelling, "+
		"or it belongs to a newer Yata version", field)
}

func validateType(td TypeDef) error {
	if td.Key == "" {
		return fmt.Errorf("missing required field: key")
	}
	if td.Label == "" {
		return fmt.Errorf("missing required field: label")
	}
	switch td.API.Kind {
	case "unit3d", "gazelle_json", "gazelle_games", "custom", "demo", "none":
	default:
		return fmt.Errorf("api.kind must be one of unit3d|gazelle_json|gazelle_games|custom|demo|none, got %q", td.API.Kind)
	}
	if td.CustomAPI != nil {
		// A type's block with a path is a whole API on its own: a tracker of
		// this type with no def of its own fetches through it as it stands.
		// Without a path it is a shared part that tracker defs complete, and
		// is checked with them.
		if err := validateCustomAPI("custom_api", td.CustomAPI, td.CustomAPI.Path != ""); err != nil {
			return err
		}
	}
	paths := map[string]string{"scrape.profile_path": td.Scrape.ProfilePath}
	if td.CustomAPI != nil {
		paths["custom_api.path"] = td.CustomAPI.Path
	}
	if td.GroupAPI != nil {
		paths["group_api.path"] = td.GroupAPI.Path
	}
	return validateDefPaths(paths)
}

// AuthMethods are the values auth_method takes; applyCustomAuth in the fetch
// package handles each.
var AuthMethods = []string{"session_cookie", "api_key_query", "api_key_header", "api_key_header_raw", "api_key_json_rpc"}

// ajaxAction is an ajax.php action's name alone: it goes into the request as
// written, so nothing that could add to the query.
var ajaxAction = regexp.MustCompile(`^[a-z0-9_]+$`)

// validateCustomAPI checks the auth settings of a custom API block. complete
// means the block is what a fetch will use, so what an auth method depends on
// must be there too; a partial block only needs what it sets to be valid.
//
// An auth_method the fetcher doesn't know sends no credentials at all, and the
// tracker's refusal then reads as a bad key: refused here, where it is a
// def problem.
func validateCustomAPI(field string, api *CustomAPI, complete bool) error {
	if api.AuthMethod != "" && !slices.Contains(AuthMethods, api.AuthMethod) {
		return fmt.Errorf("%s.auth_method must be one of %s, got %q", field, strings.Join(AuthMethods, "|"), api.AuthMethod)
	}
	if api.Method != "" && api.Method != "GET" && api.Method != "POST" {
		return fmt.Errorf("%s.method must be GET or POST, got %q", field, api.Method)
	}
	for _, a := range api.AjaxActions {
		if !ajaxAction.MatchString(a) {
			return fmt.Errorf("%s.ajax_actions must be plain action names such as \"class_progress\", got %q", field, a)
		}
	}
	if !complete {
		return nil
	}
	switch api.AuthMethod {
	case "":
		return fmt.Errorf("%s.auth_method is required (one of %s)", field, strings.Join(AuthMethods, "|"))
	case "session_cookie":
		if strings.TrimSpace(api.CookieName) == "" {
			return fmt.Errorf("%s.cookie_name is required with auth_method session_cookie", field)
		}
	case "api_key_json_rpc":
		if strings.TrimSpace(api.JSONRPCMethod) == "" {
			return fmt.Errorf("%s.json_rpc_method is required with auth_method api_key_json_rpc", field)
		}
	}
	if api.SuccessField != "" && api.SuccessValue == "" {
		return fmt.Errorf("%s.success_value is required with success_field", field)
	}
	return nil
}

// Warnings: things a def survives (it loads, and nothing is sent wrongly),
// but which are mistakes worth seeing in the Definitions list.

func typeWarnings(td TypeDef) []string {
	var out []string
	out = appendSchemaWarning(out, td.SchemaVersion)
	out = appendDateWarning(out, "last_updated", td.LastUpdated)
	out = appendRequiredFieldsWarning(out, "api.required_fields", td.API.RequiredFields)
	if td.CustomAPI != nil {
		out = appendRequiredFieldsWarning(out, "custom_api.required_fields", td.CustomAPI.RequiredFields)
		out = appendClassPercentWarnings(out, "custom_api", td.CustomAPI)
	}
	out = appendSecondRankWarnings(out, td.SecondRank)
	return appendIdentifyWarning(out, td.Scrape.Identify)
}

func trackerWarnings(td TrackerDef) []string {
	var out []string
	out = appendSchemaWarning(out, td.SchemaVersion)
	out = appendDateWarning(out, "last_updated", td.LastUpdated)
	if a := td.ApprovedBy; a != nil {
		out = appendDateWarning(out, "approved_by.date", a.Date)
		switch a.Status {
		case "", ApprovalInformal, ApprovalPending:
		default:
			out = append(out, fmt.Sprintf("approved_by.status must be %q or %q, got %q; "+
				"leave it out for an approval, which name and date record", ApprovalInformal, ApprovalPending, a.Status))
		}
	}
	if td.Retired != nil {
		out = appendDateWarning(out, "retired.date", td.Retired.Date)
	}
	if td.API != nil {
		out = appendRequiredFieldsWarning(out, "api.required_fields", td.API.RequiredFields)
		out = appendClassPercentWarnings(out, "api", td.API)
	}
	out = appendSecondRankWarnings(out, td.SecondRank)
	if td.Rules != nil && td.Rules.Ratioless && td.Rules.MinRatio > 0 {
		out = append(out, "rules.ratioless and rules.min_ratio contradict each other")
	}
	for _, g := range td.Groups {
		for _, p := range g.Perks {
			if fault := p.kindFault(); fault != "" {
				out = append(out, fmt.Sprintf("rank %q, perk %q: %s", g.Name, p.Label, fault))
			}
		}
	}
	return appendIdentifyWarning(out, td.Scrape.Identify)
}

// HasFact reports whether the perk says something an app can rely on: a kind
// this Yata knows, with a value that fits it.
func (p GroupPerk) HasFact() bool {
	return p.Kind != "" && p.kindFault() == ""
}

// kindFault says what is wrong with a perk's kind and value; "" = nothing.
func (p GroupPerk) kindFault() string {
	switch p.Kind {
	case "":
		if p.Value != 0 {
			return fmt.Sprintf("value %v has no kind", p.Value)
		}
	case PerkFreeleech:
		if p.Value < 1 || p.Value > 100 {
			return fmt.Sprintf("kind %q needs a value from 1 to 100 (percent), not %v", p.Kind, p.Value)
		}
	case PerkUploadMultiplier:
		if p.Value <= 1 {
			return fmt.Sprintf("kind %q needs a value above 1 (2 = double), not %v", p.Kind, p.Value)
		}
	case PerkHnRImmune:
		if p.Value != 0 {
			return fmt.Sprintf("kind %q takes no value, not %v", p.Kind, p.Value)
		}
	default:
		return fmt.Sprintf("kind %q isn't one this Yata knows", p.Kind)
	}
	return ""
}

// appendClassPercentWarnings: class_fields wins over class_field, so a def
// setting both has one that is never read; a percent field needs exactly a
// part and a whole.
func appendClassPercentWarnings(out []string, where string, api *CustomAPI) []string {
	if api.ClassField != "" && len(api.ClassFields) > 0 {
		out = append(out, where+".class_field is ignored: class_fields is set")
	}
	names := make([]string, 0, len(api.PercentFields))
	for canonical := range api.PercentFields {
		names = append(names, canonical)
	}
	sort.Strings(names)
	for _, canonical := range names {
		if n := len(api.PercentFields[canonical]); n != 2 {
			out = append(out, fmt.Sprintf("%s.percent_fields.%s has %d paths, not a part and a whole, so it gives nothing", where, canonical, n))
		}
	}
	return out
}

// appendSecondRankWarnings: a second rank with no field never shows, and a
// value with no match never applies.
func appendSecondRankWarnings(out []string, sr *SecondRank) []string {
	if sr == nil {
		return out
	}
	if strings.TrimSpace(sr.Field) == "" {
		out = append(out, "second_rank.field is empty, so no second badge shows")
	}
	for i, v := range sr.Values {
		if strings.TrimSpace(v.Match) == "" {
			out = append(out, fmt.Sprintf("second_rank.values[%d].match is empty, so it never applies", i))
		}
	}
	return out
}

// SchemaVersion is the def format this build reads.
const SchemaVersion = 1

func appendSchemaWarning(out []string, v int) []string {
	// Left out is read as the current version; the shipped defs all state it
	// (TestShippedDefsLoadClean).
	if v == 0 || v == SchemaVersion {
		return out
	}
	return append(out, fmt.Sprintf("schema_version %d is not the one this Yata reads (%d): "+
		"fields may be ignored or read differently", v, SchemaVersion))
}

func appendDateWarning(out []string, field, v string) []string {
	if v == "" {
		return out
	}
	if _, err := time.Parse("2006-01-02", v); err != nil {
		return append(out, fmt.Sprintf("%s must be a date as YYYY-MM-DD, got %q", field, v))
	}
	return out
}

// RequiredFieldNames are the values required_fields takes: the setup inputs
// the tracker form can make required.
var RequiredFieldNames = []string{"username", "session_cookie", "join_date"}

// appendRequiredFieldsWarning: a value the form doesn't know makes nothing
// required, so a misspelt join_date leaves account-age tracking without the
// date it needs, and nothing says so. One repeated is warned about once.
func appendRequiredFieldsWarning(out []string, field string, vs []string) []string {
	for i, v := range vs {
		if !slices.Contains(RequiredFieldNames, v) && !slices.Contains(vs[:i], v) {
			out = append(out, fmt.Sprintf("%s: %q is not a field Yata can ask for (%s), so it is ignored",
				field, v, strings.Join(RequiredFieldNames, ", ")))
		}
	}
	return out
}

func appendIdentifyWarning(out []string, v string) []string {
	switch v {
	case "", "ua", "header", "none":
		return out
	}
	return append(out, fmt.Sprintf("scrape.identify must be ua, header or none, got %q; "+
		"Yata identifies itself in the User-Agent (ua) instead", v))
}

// validateDefPaths checks every def field appended to the tracker's URL.
//
// Security: the join is concatenation, so a path not starting with exactly one
// "/" (e.g. "@evil.example/x") can send the request, and its credential, to
// another host. netguard.JoinPath enforces this at request time; this surfaces
// it in the Definitions list.
func validateDefPaths(paths map[string]string) error {
	fields := make([]string, 0, len(paths))
	for f := range paths {
		fields = append(fields, f)
	}
	sort.Strings(fields) // stable error text when several are wrong
	for _, f := range fields {
		p := paths[f]
		if p == "" {
			continue // optional here; "required" is checked where it applies
		}
		if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
			return fmt.Errorf("%s must be a path on the tracker's own site, starting with a single \"/\", got %q", f, p)
		}
	}
	return nil
}

func validateTracker(td TrackerDef, types map[string]TypeDef) error {
	switch {
	case td.Key == "":
		return fmt.Errorf("missing required field: key")
	case td.Name == "":
		return fmt.Errorf("missing required field: name")
	case td.URL == "":
		return fmt.Errorf("missing required field: url")
	case td.Type == "":
		return fmt.Errorf("missing required field: type")
	}
	if err := validateMovedFrom(td); err != nil {
		return err
	}
	if _, ok := types[td.Type]; !ok {
		return fmt.Errorf("unknown tracker type %q (no defs/types/%s.json)", td.Type, td.Type)
	}
	// A custom type needs a path from somewhere: either the tracker def's own
	// "api" block, or the type's shared "custom_api" for a family of trackers
	// running the same endpoint.
	tt := types[td.Type]
	typeHasPath := tt.CustomAPI != nil && tt.CustomAPI.Path != ""
	defHasPath := td.API != nil && td.API.Path != ""
	if tt.API.Kind == "custom" && !typeHasPath && !defHasPath {
		return fmt.Errorf("type %q requires an \"api\" object with a path in the tracker def "+
			"(or a \"custom_api\" block on the type)", td.Type)
	}
	if td.API != nil {
		if err := validateCustomAPI("api", td.API, false); err != nil {
			return err
		}
	}
	// Checked as the fetch will use it: the type's block with this def's merged
	// over it, whenever either gives a path (see APIKind). A retired tracker
	// is never contacted, so its API no longer matters.
	if td.Retired == nil && (typeHasPath || defHasPath) {
		if err := validateCustomAPI("api", mergedCustomAPI(tt.CustomAPI, td.API), true); err != nil {
			return err
		}
	}
	paths := map[string]string{"scrape.profile_path": td.Scrape.ProfilePath}
	if td.API != nil {
		paths["api.path"] = td.API.Path
	}
	if td.ExtendedStats != nil {
		paths["extended_stats.path"] = td.ExtendedStats.Path
	}
	if td.Events != nil {
		paths["events.path"] = td.Events.Path
	}
	return validateDefPaths(paths)
}

// validateMovedFrom checks a def's url where trackers are moved to it, since
// their saved keys and cookies go too.
func validateMovedFrom(td TrackerDef) error {
	if len(td.MovedFrom) == 0 {
		return nil
	}
	u, err := url.Parse(td.URL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || net.ParseIP(u.Hostname()) != nil {
		return fmt.Errorf("moved_from needs url to be an https address with a hostname, got %q", td.URL)
	}
	for _, m := range td.MovedFrom {
		if normURL(m) == normURL(td.URL) {
			return fmt.Errorf("moved_from lists the tracker's own url, %q", m)
		}
	}
	return nil
}

// validateDefBaseURL checks the one field in a definition that decides where
// Yata sends a request.
//
// `api.base_url` overrides the URL the user typed, which makes it the only
// place, with moved_from, a def file — data, and increasingly data from
// contributors — picks a destination. A tracker's API is on the public internet, so an address inside
// the user's network is never correct here and is refused rather than warned
// about.
//
// This catches the obvious form, a literal private address, at load time so a
// bad def is visible in the Definitions list rather than only when a fetch
// fails. It is not the enforcement: a hostname that RESOLVES to a private
// address passes this and is stopped at connect time by fetch.DefBaseURLPolicy,
// which is the check that cannot be evaded by DNS.
func validateDefBaseURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("api.base_url is not a valid URL: %q", raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return fmt.Errorf("api.base_url must be http or https, got %q", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("api.base_url has no host: %q", raw)
	}
	if ip := net.ParseIP(host); ip != nil {
		if err := netguard.CheckIP(ip, netguard.Policy{}); err != nil {
			return fmt.Errorf("api.base_url points at %s, which is not a public address — "+
				"a tracker API is never inside the user's own network", host)
		}
	}
	return nil
}

// ─────────────────────────────────────────────────────────────────────────────
// Lookups
// ─────────────────────────────────────────────────────────────────────────────

// Tracker returns the def for a tracker key.
func (r *Registry) Tracker(key string) (TrackerDef, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	td, ok := r.trackers[key]
	return td, ok
}

// Type returns the def for a type key.
func (r *Registry) Type(key string) (TypeDef, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	td, ok := r.types[key]
	return td, ok
}

// ExtendedStats returns the supplementary stats-endpoint spec for a tracker, or
// nil if its def doesn't declare one. Per-tracker (not on the type def) so an
// endpoint that only some UNIT3D trackers expose is never blindly requested.
func (r *Registry) ExtendedStats(trackerURL, typeKey string) *ExtendedStatsSpec {
	if td, ok := r.TrackerByURL(trackerURL); ok {
		return td.ExtendedStats
	}
	return nil
}

// Retired reports whether a tracker has shut down, and the details if so.
// Matched by URL through the def, so it needs no separate host list: a tracker
// can only be retired if Yata defined it in the first place.
func (r *Registry) Retired(trackerURL string) (RetiredSpec, bool) {
	td, ok := r.TrackerByURL(trackerURL)
	if !ok || td.Retired == nil {
		return RetiredSpec{}, false
	}
	return *td.Retired, true
}

// MaxLoginGapDays returns the tracker's inactivity policy in days, or 0 when
// no def declares one. Rules live on the tracker def rather than the type: an
// inactivity policy is a decision by the people running a site, not a property
// of the software they run.
func (r *Registry) MaxLoginGapDays(trackerURL string) int {
	td, ok := r.TrackerByURL(trackerURL)
	if !ok || td.Rules == nil {
		return 0
	}
	return td.Rules.MaxLoginGapDays
}

// HitAndRunsAreCurrent reports whether the tracker's hit_and_runs counts only
// open hit and runs (rules.hit_and_runs_are_current), not a lifetime record.
func (r *Registry) HitAndRunsAreCurrent(trackerURL string) bool {
	td, ok := r.TrackerByURL(trackerURL)
	return ok && td.Rules != nil && td.Rules.HitAndRunsAreCurrent
}

// LoginImmune reports whether a user in the named group is exempt from the
// tracker's inactivity policy: the def names the rank immunity starts at
// (rules.login_immune_from_group) and the user's group sits there or higher
// on the def's ladder. Unknown groups — the user's or the def's — are not
// immune: a policy Yata cannot rule out is one it should still warn about.
func (r *Registry) LoginImmune(trackerURL, userGroup string) bool {
	td, ok := r.TrackerByURL(trackerURL)
	if !ok || td.Rules == nil || td.Rules.LoginImmuneFromGroup == "" || userGroup == "" {
		return false
	}
	from, user := -1, -1
	for i, g := range td.Groups {
		if strings.EqualFold(g.Name, td.Rules.LoginImmuneFromGroup) {
			from = i
		}
		if strings.EqualFold(g.Name, userGroup) {
			user = i
		}
	}
	return from >= 0 && user >= from
}

// GroupAPI returns the group-ladder endpoint spec for a tracker (nil = none).
// TYPE-level, unlike ExtendedStats and Events: serving the ladder is a
// property of the platform, so a tracker on a supported platform gets one
// without needing a def of its own. Resolved through the def when there is one
// so an explicit type always beats the caller's guess.
func (r *Registry) GroupAPI(trackerURL, typeKey string) *GroupAPISpec {
	if td, ok := r.TrackerByURL(trackerURL); ok && td.Type != "" {
		typeKey = td.Type
	}
	if tt, ok := r.Type(typeKey); ok {
		return tt.GroupAPI
	}
	return nil
}

// Events returns the site-events endpoint spec for a tracker (nil = none).
// Tracker-level only, like ExtendedStats: whether an install exposes the
// endpoint is a fact about that install, not about its software.
func (r *Registry) Events(trackerURL, typeKey string) *EventsSpec {
	if td, ok := r.TrackerByURL(trackerURL); ok {
		return td.Events
	}
	return nil
}

// TrackerByURL matches a tracker def by base URL (or alias), comparing
// case-insensitively with trailing slashes stripped.
func (r *Registry) TrackerByURL(rawURL string) (TrackerDef, bool) {
	needle := normURL(rawURL)
	if needle == "" {
		return TrackerDef{}, false
	}
	is := func(u string) bool { return normURL(u) == needle }
	var moved TrackerDef
	found := false
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, td := range r.trackers {
		if is(td.URL) || slices.ContainsFunc(td.Aliases, is) {
			return td, true
		}
		// Only where no def has the address now.
		if !found && slices.ContainsFunc(td.MovedFrom, is) {
			moved, found = td, true
		}
	}
	return moved, found
}

// CurrentURL returns the address of the site at rawURL: the def's url where
// rawURL is one the site has moved from, and rawURL itself otherwise.
func (r *Registry) CurrentURL(rawURL string) string {
	needle := normURL(rawURL)
	td, ok := r.TrackerByURL(rawURL)
	if ok && slices.ContainsFunc(td.MovedFrom, func(u string) bool { return normURL(u) == needle }) {
		return strings.TrimRight(td.URL, "/")
	}
	return rawURL
}

func normURL(u string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(u), "/"))
}

// Routes returns the contents of pathways/routes.json as last (re)loaded; nil
// when there is none.
func (r *Registry) Routes() []byte {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.routes
}

// Trackers returns all tracker defs sorted by key.
func (r *Registry) Trackers() []TrackerDef {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]TrackerDef, 0, len(r.order))
	for _, k := range r.order {
		out = append(out, r.trackers[k])
	}
	return out
}

// Types returns all type defs.
func (r *Registry) Types() []TypeDef {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]TypeDef, 0, len(r.types))
	for _, t := range r.types {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Issues returns load problems from the last (re)load.
func (r *Registry) Issues() []LoadIssue {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]LoadIssue(nil), r.issues...)
}
