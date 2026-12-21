package defs

import (
	"encoding/json"
	"regexp"
	"testing"
)

// Mistakes in a perk's kind or value are warned about; the def still loads.
func TestPerkKindMistakesAreWarned(t *testing.T) {
	load := func(rules, perks string) *Registry {
		t.Helper()
		r, err := Load(writeDefs(t, []string{"types", "trackers"}, map[string]string{
			"types/plain.json": plainType,
			"trackers/t.json": `{"schema_version":1,"key":"t","name":"T","url":"https://t.example","type":"plain",
				"rules":` + rules + `,"groups":[{"name":"Owl","style":{},"requirements":{},"perks":[` + perks + `]}]}`,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := r.Tracker("t"); !ok {
			t.Fatalf("the tracker def was skipped: %+v", r.Issues())
		}
		return r
	}

	good := load(`{"ratioless":true}`, `{"icon":"","label":"Half off","kind":"freeleech","value":50},
		{"icon":"","label":"Double","kind":"upload_multiplier","value":2},
		{"icon":"","label":"Immune","kind":"hnr_immune"},
		{"icon":"","label":"Send invites"}`)
	if issues := good.Issues(); len(issues) > 0 {
		t.Errorf("issues for clean perks: %+v", issues)
	}
	td, _ := good.Tracker("t")
	if p := td.Groups[0].Perks[0]; p.Kind != PerkFreeleech || p.Value != 50 {
		t.Errorf("perk read as %+v", p)
	}
	if !td.Rules.Ratioless {
		t.Error("ratioless wasn't read")
	}

	for perk, msg := range map[string]string{
		`"kind":"freeleech"`:                   "needs a value from 1 to 100",
		`"kind":"freeleech","value":0.5`:       "needs a value from 1 to 100",
		`"kind":"freeleech","value":101`:       "needs a value from 1 to 100",
		`"kind":"upload_multiplier","value":1`: "needs a value above 1",
		`"kind":"hnr_immune","value":1`:        "takes no value",
		`"kind":"free_snacks"`:                 "isn't one this Yata knows",
		`"value":50`:                           "value 50 has no kind",
	} {
		r := load(`{}`, `{"icon":"","label":"Odd one",`+perk+`}`)
		if !hasWarning(r, "t.json", `rank "Owl", perk "Odd one"`) || !hasWarning(r, "t.json", msg) {
			t.Errorf("%s: no warning with %q in %+v", perk, msg, r.Issues())
		}
	}
	if r := load(`{"ratioless":true,"min_ratio":0.4}`, ``); !hasWarning(r, "t.json", "contradict") {
		t.Errorf("no warning for ratioless with a minimum: %+v", r.Issues())
	}
}

// Other apps read the kind, not the label. A shipped perk that says one of
// these things in its label has to say it in its kind too.
func TestShippedPerksHaveTheirKind(t *testing.T) {
	r, err := Load("../../defs")
	if err != nil {
		t.Fatal(err)
	}
	says := map[string]*regexp.Regexp{
		PerkFreeleech:        regexp.MustCompile(`(?i)freeleech`),
		PerkUploadMultiplier: regexp.MustCompile(`(?i)double upload|upload (duplo|em dobro)`),
		PerkHnRImmune:        regexp.MustCompile(`(?i)\bh&r|\bhnr|hit (&|and) run|hit 'n' run`),
	}
	percent := regexp.MustCompile(`(\d+)%`)
	tokens := regexp.MustCompile(`(?i)token`) // freeleech tokens to spend, not freeleech
	found := 0
	for _, d := range r.Trackers() {
		for _, g := range d.Groups {
			for _, p := range g.Perks {
				for kind, re := range says {
					if !re.MatchString(p.Label) || tokens.MatchString(p.Label) {
						continue
					}
					found++
					if p.Kind != kind {
						t.Errorf("%s, rank %q: perk %q has kind %q, want %q", d.Key, g.Name, p.Label, p.Kind, kind)
					}
				}
				if m := percent.FindStringSubmatch(p.Label); m != nil && p.Kind == PerkFreeleech {
					if want, _ := json.Number(m[1]).Float64(); p.Value != want {
						t.Errorf("%s, rank %q: perk %q has value %v", d.Key, g.Name, p.Label, p.Value)
					}
				}
			}
		}
	}
	if found == 0 {
		t.Error("no shipped perk was checked")
	}
}

// A ladder the tracker serves can carry kinds too. One Yata doesn't know, or
// with a value that doesn't fit, leaves a plain label and never costs the
// ladder.
func TestLadderFromAPIPerkKinds(t *testing.T) {
	const body = `{"auto":[{"title":"Sprout","perks":[
		{"label":"Half off","kind":"freeleech","value":50},
		{"label":"Immune","kind":"hnr_immune"},
		{"label":"Text value","kind":"freeleech","value":"50"},
		{"label":"Too much","kind":"freeleech","value":500},
		{"label":"Unknown","kind":"site","value":3},
		{"label":"Odd","kind":7,"value":{}}]}]}`
	want := []GroupPerk{
		{Label: "Half off", Kind: PerkFreeleech, Value: 50},
		{Label: "Immune", Kind: PerkHnRImmune},
		{Label: "Text value"}, {Label: "Too much"}, {Label: "Unknown"}, {Label: "Odd"},
	}
	// Directly, and by way of the store.
	stored, err := CanonicalLadder([]byte(body), traxarySpec())
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"served": []byte(body), "stored": stored} {
		got := LadderFromAPI(b, traxarySpec())
		if len(got) != 1 || len(got[0].Perks) != len(want) {
			t.Fatalf("%s: ladder = %+v", name, got)
		}
		for i, p := range got[0].Perks {
			if p != want[i] {
				t.Errorf("%s: perk %d = %+v, want %+v", name, i, p, want[i])
			}
		}
	}
}
