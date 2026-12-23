package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Yata-Dash/Yata-Dash/internal/defbundle"
	"github.com/Yata-Dash/Yata-Dash/internal/defs"
	"github.com/Yata-Dash/Yata-Dash/internal/fsperm"
	"github.com/Yata-Dash/Yata-Dash/internal/models"
	"github.com/Yata-Dash/Yata-Dash/internal/pathways"
	"github.com/Yata-Dash/Yata-Dash/internal/store"
	"github.com/Yata-Dash/Yata-Dash/internal/version"
)

// Definition updates: newer definitions, pathways data and opt-outs without a
// new Yata. An update check downloads the signed file the definitions workflow
// publishes (package defbundle) and shows what it would change; only a click
// puts it to use. It is then kept beside the database and laid over the
// installed definitions at every start (defs.Registry.Use).

const publishedDefsURL = "https://raw.githubusercontent.com/Yata-Dash/Yata-Dash/definitions/" + defbundle.FileName

// definitionKeys are the keys a file may be signed with. None turns all of
// this off.
var definitionKeys = defbundle.Trusted()

// foundDefs is what the checks found.
type foundDefs struct {
	mu     sync.Mutex
	file   []byte
	bundle *defbundle.Bundle // nil = nothing this Yata can use
	err    string            // why the last check failed; what one before it found stays
}

func (f *foundDefs) set(file []byte, b *defbundle.Bundle, err string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bundle != nil && (err != "" || b != nil && b.Published.Before(f.bundle.Published)) {
		f.err = err // failed, began earlier, or got a copy from a cache on the way
		return
	}
	if b != nil && b.App < version.Version { // it would go back to before this Yata
		file, b = nil, nil
	}
	f.file, f.bundle, f.err = file, b, err
}

// used ends the error of a check from before b was put to use.
func (f *foundDefs) used(b *defbundle.Bundle) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bundle == b {
		f.err = ""
	}
}

func (f *foundDefs) get() (file []byte, b *defbundle.Bundle, err string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.file, f.bundle, f.err
}

// definitionsStatus is what the file found would do. The changes are worked out
// when asked: they depend on the installed files, which the user can edit.
type definitionsStatus struct {
	Available bool         `json:"update_available"`
	Published int64        `json:"published,omitempty"` // unix seconds
	Changes   defs.Changes `json:"changes"`
	MovedKeys []movedKey   `json:"moved_keys,omitempty"`
	Error     string       `json:"error,omitempty"`
}

// movedKey is one of the user's trackers, and an address that its key or cookie
// would be sent to and isn't now.
type movedKey struct {
	Tracker string `json:"tracker"`
	Address string `json:"address"`
}

// movedKeys compares where each tracker's requests go now and with the
// definitions in next, whichever definition or platform decides it.
func movedKeys(d *Deps, next *defs.Registry) (out []movedKey) {
	addresses := func(reg *defs.Registry, t models.Tracker) []string {
		site := reg.CurrentURL(t.URL)
		if api := reg.ResolveCustomAPI(site, t.Type); api != nil && strings.TrimSpace(api.BaseURL) != "" {
			return []string{site, api.BaseURL}
		}
		return []string{site}
	}
	for _, t := range d.Cfg.Trackers() {
		now := addresses(d.Reg, t)
		for _, to := range addresses(next, t) {
			if !slices.ContainsFunc(now, func(from string) bool { return storedSecretFollows(from, to) }) {
				out = append(out, movedKey{Tracker: trackerLabel(d, t), Address: to})
			}
		}
	}
	return out
}

// UsePublishedDefs puts the definitions file from an earlier update to use, if
// there is one. Call it at startup, before anything reads the definitions.
func UsePublishedDefs(d *Deps) {
	file, err := os.ReadFile(d.DefsFile)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var b *defbundle.Bundle
	if err == nil {
		b, err = defbundle.Open(file, definitionKeys)
	}
	if err == nil && b.App < version.Version {
		d.logInfof("defs: this Yata came with newer definitions than %s, so that isn't used", d.DefsFile)
		return
	}
	if err == nil {
		err = d.Reg.Use(b)
	}
	if err != nil {
		d.logWarnf("defs: %s wasn't used, only the definitions Yata came with: %v", d.DefsFile, err)
		return
	}
	d.logInfof("defs: using those published %s: %d tracker defs, %d types",
		b.Published.Format(time.RFC3339), len(d.Reg.Trackers()), len(d.Reg.Types()))
}

// fetchPublishedDefs downloads the published file and remembers it if it is of
// any use here.
func fetchPublishedDefs(d *Deps, url string) {
	if len(definitionKeys) == 0 {
		return
	}
	file, err := getFromRepo(url, defbundle.MaxSize)
	var status *httpErr
	if errors.As(err, &status) && status.code == http.StatusNotFound {
		d.found.set(nil, nil, "") // nothing published yet
		return
	}
	var b *defbundle.Bundle
	if err == nil {
		b, err = defbundle.Open(file, definitionKeys)
	}
	if err != nil {
		d.logWarnf("updates: the published definitions can't be used: %v", err)
		d.found.set(nil, nil, err.Error())
		return
	}
	d.found.set(file, b, "")
}

// candidate is what the checks found, unless that is older than what is in
// use: asked each time, as a check can end after an update.
func candidate(d *Deps) (file []byte, b *defbundle.Bundle, errMsg string) {
	file, b, errMsg = d.found.get()
	if now := d.Reg.Published(); b != nil && now != nil && b.Published.Before(now.Published) {
		return nil, nil, errMsg
	}
	return file, b, errMsg
}

// addDefinitions fills in what is known about definition updates. With a file
// found, that decides what is newer, not versions.json: it is what can be had.
func addDefinitions(d *Deps, s *updateStatus) {
	_, b, errMsg := candidate(d)
	if b == nil {
		if errMsg != "" {
			s.Definitions = &definitionsStatus{Error: errMsg}
		}
		return
	}
	next, changes, err := d.Reg.Preview(b)
	if err != nil {
		s.Definitions = &definitionsStatus{Error: err.Error()}
		return
	}
	s.Definitions = &definitionsStatus{
		Available: changes.Any(), Published: b.Published.Unix(), Changes: changes, MovedKeys: movedKeys(d, next), Error: errMsg}
	s.Defs.Latest, s.Defs.Available = max(s.Defs.Current, changes.Updated), changes.Any() && !changes.OnlyPathways()
	s.Pathways.Latest, s.Pathways.Available = s.Pathways.Current, changes.Pathways
	if changes.Pathways {
		if p, err := pathways.Parse(next.Routes()); err == nil {
			s.Pathways.Latest = pathwaysVersion(p)
		}
	}
}

// POST /api/updates/definitions {"published": …} — use the definitions the last
// check found. published is the one whose changes the user was shown: a check
// since may have found others.
func applyDefinitions(d *Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var shown struct {
			Published int64 `json:"published"`
		}
		if err := json.NewDecoder(r.Body).Decode(&shown); err != nil {
			jsonError(w, "bad_request", http.StatusBadRequest)
			return
		}
		d.changingDefs.Lock()
		defer d.changingDefs.Unlock()
		file, b, _ := candidate(d)
		if b == nil {
			jsonError(w, "check_first", http.StatusConflict)
			return
		}
		if b.Published.Unix() != shown.Published {
			jsonError(w, "changed_since", http.StatusConflict)
			return
		}
		_, changes, err := d.Reg.Preview(b)
		if err == nil {
			err = useDefsFile(d, file, b)
		}
		if err != nil {
			d.logErrorf("defs: updating failed — %v", err)
			jsonError(w, err.Error(), http.StatusInternalServerError)
			return
		}
		d.found.used(b)
		definitionsChanged(d)
		d.logInfof("defs: updated to those published %s — %s", b.Published.Format(time.RFC3339), describeChanges(changes))
		var last store.Alert
		if d.DB != nil {
			last, _ = d.DB.LatestAlert(definitionsRuleID)
		}
		s := buildStatus(d)
		// Its notice is dealt with, unless a check has found newer ones since.
		if last.ID != 0 && last.ReadAt == 0 && (s.Definitions == nil || !s.Definitions.Available) {
			_ = d.DB.MarkAlertsRead([]int64{last.ID}, time.Now().UTC())
		}
		jsonOK(w, s)
	}
}

// useDefsFile puts the bundle b, from file, to use from now on. Kept first: if
// it can't be, nothing changes. If it then can't be used, the file from before
// is put back, or the next start would try it again.
func useDefsFile(d *Deps, file []byte, b *defbundle.Bundle) error {
	before, err := os.ReadFile(d.DefsFile)
	none := errors.Is(err, fs.ErrNotExist)
	if err != nil && !none {
		return err
	}
	if err := keepDefsFile(d.DefsFile, file); err != nil {
		return err
	}
	err = d.Reg.Use(b)
	switch {
	case err == nil:
		return nil
	case none:
		return errors.Join(err, os.Remove(d.DefsFile))
	default:
		return errors.Join(err, keepDefsFile(d.DefsFile, before))
	}
}

// keepDefsFile writes the file whole or not at all.
func keepDefsFile(path string, file []byte) error {
	partial := path + ".partial"
	if err := os.WriteFile(partial, file, fsperm.FileMode); err != nil {
		return err
	}
	if err := os.Rename(partial, path); err != nil {
		os.Remove(partial)
		return err
	}
	return nil
}

// definitionsChanged brings what depends on the definitions up to date with
// them. Call it whenever they have been read again.
func definitionsChanged(d *Deps) {
	// A corrected declaration should stop warning on the next fetch, and a
	// newly-broken one should warn again rather than staying quiet because
	// the previous version already did.
	resetCapDriftMemory()
	LoadPathways(d)
	MoveTrackers(d)
	ForgetOptedOutAlerts(d)
}

// describeChanges is a line for the log and the alert.
func describeChanges(c defs.Changes) string {
	n := map[string]int{}
	for _, t := range c.Trackers {
		n[t.Change]++
	}
	var out []string
	add := func(count int, what string) {
		if count > 0 {
			out = append(out, fmt.Sprintf("%d %s", count, what))
		}
	}
	add(n["added"], "new")
	add(n["changed"], "changed")
	add(n["removed"], "removed")
	add(len(c.OptOuts), "opted out")
	add(len(c.OptedIn), "no longer opted out")
	if len(c.Types) > 0 {
		out = append(out, "platforms")
	}
	if c.Pathways {
		out = append(out, "pathways")
	}
	return strings.Join(out, ", ")
}

const definitionsRuleID = "yata_definitions"

// announceDefinitions raises one in-app alert per published file that would
// change something here. When none would any more, as after an update of Yata
// that brought the same definitions, the last notice is dealt with.
func announceDefinitions(d *Deps, s updateStatus) {
	if s.Definitions == nil || !s.Definitions.Available {
		if s.Definitions != nil && s.Definitions.Error != "" || d.DB == nil {
			return
		}
		if last, ok := d.DB.LatestAlert(definitionsRuleID); ok && last.ReadAt == 0 {
			_ = d.DB.MarkAlertsRead([]int64{last.ID}, time.Now().UTC())
		}
		return
	}
	day := time.Unix(s.Definitions.Published, 0).UTC().Format("2006-01-02")
	raiseUpdateAlert(d, store.Alert{
		RuleID: definitionsRuleID, RuleName: "Definitions update",
		Title: "Tracker definitions of " + day + " are available",
		Body:  "Changes: " + describeChanges(s.Definitions.Changes) + ".",
	}, func(last, a store.Alert) bool {
		// Two files can say the same, but only one can be older than the notice.
		return last.Title == a.Title && last.Body == a.Body && last.At >= s.Definitions.Published
	})
}
