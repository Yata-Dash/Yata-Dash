package defs

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/Yata-Dash/Yata-Dash/internal/defbundle"
)

// How a published bundle (package defbundle) is laid over the installed files.
// The installed folder is never written to. For each file:
//
//   - the installed one is the published one, or an earlier one: the published
//     one is used;
//   - the installed one was never published (the user edited it, or it came
//     with a newer build): it stays, and is named in kept;
//   - the published one doesn't load cleanly here (it uses something a newer
//     Yata added): the installed one stays, and it is named in held;
//   - the published one is a type that a definition of the user's own doesn't
//     load with: the installed one stays, and it is named in needed.
//
// Trackers wait with their type: they were tested with the published one.

const (
	optOutFile = "optout.json"
	routesFile = "pathways/routes.json"
	// routesSchema is the format of the pathways data this build reads.
	routesSchema = 1
)

func readableRoutes(data []byte) bool {
	var head struct {
		SchemaVersion int `json:"schema_version"`
	}
	return json.Unmarshal(data, &head) == nil && head.SchemaVersion == routesSchema
}

// defFile is one definition file, by its path in the definitions folder with
// forward slashes.
type defFile struct {
	path      string
	data      []byte
	err       error // why it couldn't be read
	published bool
	installed *defFile // for a published one, the installed one it replaces
	removed   bool     // an installed one of ours that isn't published any more
}

// layer returns the files of a subfolder that are to be loaded: the installed
// ones, replaced by the published where that is newer, then those that are only
// published. A tracker removed since is left out. A type isn't: a definition of
// the user's own may need it.
func (l *loaded) layer(dir, sub string, b *defbundle.Bundle) ([]defFile, error) {
	names, err := filepath.Glob(filepath.Join(dir, sub, "*.json"))
	if err != nil {
		return nil, err
	}
	var out []defFile
	have := map[string]bool{}
	for _, name := range names {
		f := readFile(dir, sub+"/"+filepath.Base(name))
		have[f.path] = true
		if f = l.pick(f, b); f.removed && sub == "trackers" {
			continue
		}
		out = append(out, f)
	}
	if b == nil {
		return out, nil
	}
	var added []string
	for p := range b.Files {
		if path.Dir(p) == sub && path.Ext(p) == ".json" && !have[p] {
			added = append(added, p)
		}
	}
	sort.Strings(added)
	for _, p := range added {
		out = append(out, defFile{path: p, data: []byte(b.Files[p]), published: true})
	}
	return out, nil
}

func readFile(dir, path string) defFile {
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
	return defFile{path: path, data: data, err: err}
}

// pick chooses between an installed file and the published one.
func (l *loaded) pick(f defFile, b *defbundle.Bundle) defFile {
	if b == nil || f.err != nil {
		return f
	}
	id := defbundle.ID(f.data)
	published, there := b.Files[f.path]
	switch {
	case there && defbundle.ID([]byte(published)) == id:
		return f
	case slices.Contains(b.Older[f.path], id):
		if !there {
			f.removed = true
			return f
		}
		return defFile{path: f.path, data: []byte(published), published: true, installed: &f}
	case there:
		l.kept = append(l.kept, nameIn(f))
	}
	return f
}

// hasTracker reports whether the same tracker is loaded already, by its key or
// one of its addresses.
func (l *loaded) hasTracker(td TrackerDef) bool {
	if _, ok := l.trackers[td.Key]; ok {
		return true
	}
	urls := func(td TrackerDef) []string { return append([]string{td.URL}, td.Aliases...) }
	for _, other := range l.trackers {
		for _, u := range urls(other) {
			if slices.ContainsFunc(urls(td), func(v string) bool { return normURL(u) == normURL(v) }) {
				return true
			}
		}
	}
	return false
}

// readOptOuts loads the opt-out list (optional file). Trackers on it cannot be
// added. The published list replaces an earlier one of ours; with any other
// both count, so that nothing takes an opt-out away that Yata came with.
func (l *loaded) readOptOuts(dir string, b *defbundle.Bundle) {
	const file = optOutFile
	f := readFile(dir, file)
	if errors.Is(f.err, fs.ErrNotExist) {
		f.data, f.err = []byte("[]"), nil
	}
	parse := func(f defFile) (list []OptOutEntry) {
		warning, err := "", f.err
		if err == nil {
			warning, err = decodeJSON(f.data, &list)
		}
		if err != nil {
			l.fault(file, err)
			return nil
		}
		if warning != "" {
			l.warn(file, []string{warning})
		}
		return list
	}
	installed := parse(f)
	l.optout = installed
	if b == nil {
		return
	}
	// Whatever a newer Yata has added to an entry, its host still counts.
	var published []OptOutEntry
	if json.Unmarshal([]byte(b.Files[file]), &published) != nil {
		return
	}
	l.optout = published
	if id := defbundle.ID(f.data); id == defbundle.ID([]byte(b.Files[file])) || slices.Contains(b.Older[file], id) {
		return
	}
	for _, e := range installed {
		if !slices.ContainsFunc(published, func(o OptOutEntry) bool { return strings.EqualFold(o.Host, e.Host) }) {
			l.optout = append(l.optout, e)
		}
	}
}

// readRoutes loads the pathways data (optional file), which package pathways
// reads.
func (l *loaded) readRoutes(dir string, b *defbundle.Bundle) {
	const file = routesFile
	f := readFile(dir, file)
	switch {
	case errors.Is(f.err, fs.ErrNotExist):
		if b != nil && b.Files[file] != "" {
			f = defFile{path: file, data: []byte(b.Files[file]), published: true}
		}
	case f.err != nil:
		l.fault(file, f.err)
	default:
		f = l.pick(f, b)
	}
	if f.published && !readableRoutes(f.data) {
		l.held = append(l.held, "Pathways")
		if f.installed == nil {
			return
		}
		f = *f.installed
	}
	l.routes = f.data
}

func nameOr(name, path string) string {
	if name != "" {
		return name
	}
	return strings.TrimSuffix(filepath.Base(path), ".json")
}

// nameIn is what a definition calls itself, as far as it can be read.
func nameIn(f defFile) string {
	var td struct {
		Name  string `json:"name"`
		Label string `json:"label"`
	}
	_ = json.Unmarshal(f.data, &td)
	if f.path == routesFile {
		return "Pathways"
	}
	return nameOr(td.Name+td.Label, f.path)
}

// Changes is what using a published bundle does to the definitions in use.
type Changes struct {
	Trackers []TrackerChange `json:"trackers,omitempty"`
	Types    []string        `json:"types,omitempty"` // changed platforms, by label
	OptOuts  []string        `json:"opt_outs,omitempty"`
	OptedIn  []string        `json:"opted_in,omitempty"` // no longer on the opt-out list
	Pathways bool            `json:"pathways,omitempty"`
	// Updated is the newest last_updated there would be.
	Updated string `json:"updated,omitempty"`
	// Not changes: the published definitions left out because the user has their
	// own version, and because they need a newer Yata.
	Kept []string `json:"kept,omitempty"`
	Held []string `json:"held,omitempty"`
	// Needed are left out too: a platform that a definition of the user's own
	// only works with as it is, and the trackers published with the new one.
	Needed []string `json:"needed,omitempty"`
}

// TrackerChange is one tracker's definition.
type TrackerChange struct {
	Name   string `json:"name"`
	Change string `json:"change"` // added | changed | removed
	// Address is where the tracker's key goes from now on, when that changes.
	Address string `json:"address,omitempty"`
}

// Any reports whether anything would change.
func (c Changes) Any() bool {
	return len(c.Trackers)+len(c.Types)+len(c.OptOuts)+len(c.OptedIn) > 0 || c.Pathways
}

// OnlyPathways reports whether no definition would change.
func (c Changes) OnlyPathways() bool {
	c.Pathways = false
	return !c.Any()
}

// Preview says what Use would change, without changing anything.
func (r *Registry) Preview(b *defbundle.Bundle) (Changes, error) {
	next, err := r.read(b)
	if err != nil {
		return Changes{}, err
	}
	r.mu.RLock()
	now := r.loaded
	r.mu.RUnlock()
	c := Changes{Kept: next.kept, Held: next.held, Needed: next.needed, Pathways: defbundle.ID(now.routes) != defbundle.ID(next.routes)}
	for _, key := range next.order {
		td := next.trackers[key]
		c.Updated = max(c.Updated, td.LastUpdated)
		old, had := now.trackers[key]
		switch {
		case !had:
			c.Trackers = append(c.Trackers, TrackerChange{Name: td.Name, Change: "added"})
		case now.ids["trackers/"+key] != next.ids["trackers/"+key]:
			ch := TrackerChange{Name: td.Name, Change: "changed"}
			if a := keyAddress(td); a != keyAddress(old) || len(td.MovedFrom) > len(old.MovedFrom) {
				ch.Address = a
			}
			c.Trackers = append(c.Trackers, ch)
		}
	}
	for _, key := range now.order {
		if _, still := next.trackers[key]; !still {
			c.Trackers = append(c.Trackers, TrackerChange{Name: now.trackers[key].Name, Change: "removed"})
		}
	}
	for key, td := range next.types {
		c.Updated = max(c.Updated, td.LastUpdated)
		if now.ids["types/"+key] != next.ids["types/"+key] {
			c.Types = append(c.Types, td.Label)
		}
	}
	sort.Strings(c.Types)
	c.OptOuts = missingFrom(now.optout, next.optout)
	c.OptedIn = missingFrom(next.optout, now.optout)
	return c, nil
}

// keyAddress is where a tracker's key is sent. No published type has a say in
// it (see parseType).
func keyAddress(td TrackerDef) string {
	if td.API != nil && td.API.BaseURL != "" {
		return td.API.BaseURL
	}
	return td.URL
}

// missingFrom names the entries of list whose host isn't in the other.
func missingFrom(other, list []OptOutEntry) []string {
	var out []string
	for _, e := range list {
		if !slices.ContainsFunc(other, func(o OptOutEntry) bool { return strings.EqualFold(o.Host, e.Host) }) {
			out = append(out, nameOr(e.Name, e.Host))
		}
	}
	return out
}

// Check returns what is wrong with a bundle's files on their own: anything
// that would make a Yata of this version complain about one or leave it out.
// tools/defbundle publishes nothing with a fault.
func Check(b *defbundle.Bundle) error {
	l := &loaded{types: map[string]TypeDef{}, trackers: map[string]TrackerDef{}}
	var faults []string
	fault := func(path string, warnings []string, err error) {
		if err != nil {
			warnings = append(warnings, err.Error())
		}
		for _, w := range warnings {
			faults = append(faults, path+": "+w)
		}
	}
	files := func(sub string) (out []defFile) {
		for _, p := range slices.Sorted(maps.Keys(b.Files)) {
			if path.Dir(p) == sub {
				out = append(out, defFile{path: p, data: []byte(b.Files[p]), published: true})
			}
		}
		return out
	}
	for _, f := range files("types") {
		td, warnings, err := parseType(f)
		if _, dup := l.types[td.Key]; dup && err == nil {
			err = fmt.Errorf("another file has the key %q", td.Key)
		}
		fault(f.path, warnings, err)
		l.types[td.Key] = td
	}
	for _, f := range files("trackers") {
		td, warnings, err := parseTracker(f, l.types)
		if err == nil && l.hasTracker(td) {
			err = errors.New("another file has its key or one of its addresses")
		}
		fault(f.path, warnings, err)
		l.trackers[td.Key] = td
	}
	var list []OptOutEntry
	warning, err := decodeJSON([]byte(b.Files[optOutFile]), &list)
	if warning != "" {
		err = errors.New(warning)
	}
	fault(optOutFile, nil, err)
	if !readableRoutes([]byte(b.Files[routesFile])) {
		fault(routesFile, nil, fmt.Errorf("not pathways data of schema_version %d", routesSchema))
	}
	if len(faults) > 0 {
		return errors.New(strings.Join(faults, "; "))
	}
	return nil
}
