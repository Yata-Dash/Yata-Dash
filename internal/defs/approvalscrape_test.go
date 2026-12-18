package defs

import "testing"

// Scraping a tracker needs its staff's approval, recorded in its def. No def
// (a tracker added by hand) and a def nobody has approved are the same: the
// type's own settings can't switch scraping on, and neither can the def's.
func TestScrapingNeedsAnApprovedDef(t *testing.T) {
	const typeJSON = `{"schema_version":1,"key":"fam","label":"Family","api":{"kind":"unit3d"},
		"capabilities":{"api_stats":["uploaded"]}}`
	cases := []struct {
		name       string
		noDef      bool
		extra      string // fields added to the def
		unapproved bool
		disabled   bool
	}{
		{"no def", true, "", true, true},
		{"def, no approval", false, "", true, true},
		{"def, asked and waiting", false, `,"approved_by":{"status":"pending"}`, true, true},
		{"def, informal yes", false, `,"approved_by":{"status":"informal","note":"fine by us"}`, true, true},
		{"def, approved", false, `,"approved_by":{"name":"alice","date":"2026-01-01"}`, false, false},
		{"def, approved but API only", false, `,"approved_by":{"name":"alice","date":"2026-01-01"},"scrape":{"disable_scraping":true}`, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			url := "https://t.example"
			if c.noDef {
				url = "https://other.example" // the one def is for another site
			}
			reg := capsRegistry(t, typeJSON,
				`{"schema_version":1,"key":"t","name":"T","url":"`+url+`","type":"fam"`+c.extra+`}`)
			rs := reg.ResolveScrape("https://t.example", "fam")
			if rs.Unapproved != c.unapproved || rs.DisableScraping != c.disabled {
				t.Errorf("unapproved=%v disabled=%v, want %v %v", rs.Unapproved, rs.DisableScraping, c.unapproved, c.disabled)
			}
		})
	}
}
