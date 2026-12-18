package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/pathways"
)

// audit reads every route whose source tracker has a def with its own ranks,
// the way the app will, and lists what it can't use: requirements it can't
// read (shown to users as "check on the tracker") and rank names that aren't
// on that tracker's ladder (an abbreviation, an old name, or a def to fix).
// Trackers whose ladder the site serves can't be checked here.
func audit(routesPath, defsDir string) error {
	p, err := pathways.Load(routesPath)
	if err != nil {
		return err
	}
	reg, err := defs.Load(defsDir)
	if err != nil {
		return err
	}
	type finding struct{ route, what string }
	byTracker := map[string][]finding{}
	checked, clean := 0, 0
	for _, r := range p.Routes {
		td, ok := matchDef(reg, p, r.From)
		if !r.Active || !ok || len(td.Groups) == 0 { // the app never evaluates an inactive route
			continue
		}
		checked++
		var found []finding
		var walk func(q pathways.Req)
		walk = func(q pathways.Req) {
			switch q.Kind {
			case "unknown":
				found = append(found, finding{r.To, fmt.Sprintf("can't read %q", q.Raw)})
			case "class":
				for _, c := range q.Classes {
					if defs.LadderIndex(td.Groups, c) < 0 {
						found = append(found, finding{r.To, fmt.Sprintf("%q isn't one of its ranks", c)})
					}
				}
			case "any_of":
				for _, set := range q.AnyOf {
					for _, atom := range set {
						walk(atom)
					}
				}
			}
		}
		for _, q := range pathways.ParseReqs(r.Reqs) {
			walk(q)
		}
		if len(found) == 0 {
			clean++
			continue
		}
		byTracker[r.From] = append(byTracker[r.From], found...)
	}
	fmt.Printf("audit: %d active routes start on a tracker with a def and its ranks; %d read in full\n", checked, clean)
	names := make([]string, 0, len(byTracker))
	for n := range byTracker {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Printf("  %s\n", n)
		for _, f := range byTracker[n] {
			fmt.Printf("    → %s: %s\n", f.route, f.what)
		}
	}
	return nil
}

// matchDef is the app's pathway-name-to-def match (internal/api): name, key,
// or the dataset's abbreviation against the def's.
func matchDef(reg *defs.Registry, p *pathways.Data, name string) (defs.TrackerDef, bool) {
	abbr := p.Abbr[name]
	for _, td := range reg.Trackers() {
		if strings.EqualFold(td.Name, name) || strings.EqualFold(td.Key, name) ||
			(abbr != "" && strings.EqualFold(td.Abbr, abbr)) {
			return td, true
		}
	}
	return defs.TrackerDef{}, false
}
