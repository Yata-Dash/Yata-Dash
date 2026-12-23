package scrape

import (
	"maps"
	"testing"
)

// A rank helper repeats the stats' labels beside "have / need", above the
// statistics themselves.
const rankHelperPage = `<html><body>
<section class="panelV2 rank-helper">
  <ul><li class="rank-helper__row"><div>
    <span class="rank-helper__name"><i></i> Average seedtime</span>
    <span><strong>85 days</strong> <span>/ 90 days</span></span>
  </div></li>
  <li><div><span>Uploads</span> <span><strong>7</strong> <span>/ 15</span></span></div></li></ul>
</section>
<section class="panelV2 rank-helper-notes"><dl><dt>Warnings</dt><dd>1</dd></dl></section>
<section class="panelV2"><dl>
  <dt>Average seedtime</dt><dd>2M 3W 4D 18h 33m 26s</dd>
  <dt>Total uploads (Non-Anonymous)</dt><dd>4</dd>
</dl></section>
<script>if (a && b < 1) { x = "</" + "p>" }</script>
</body></html>`

func TestIgnoredSectionsAreNotRead(t *testing.T) {
	want := map[string]string{
		"avg_seed_time": "2M 3W 4D 18h 33m 26s", "uploads_approved": "4",
		// Its class only starts with the ignored one.
		"warnings": "1",
	}
	got := ExtractFromHTML(rankHelperPage, Spec{IgnoreClasses: []string{"rank-helper"}})
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	// Without the setting the helper is read first, which is why it exists.
	if got := ExtractFromHTML(rankHelperPage, Spec{}); got["avg_seed_time"] != "85 days / 90 days" {
		t.Errorf("without ignore_classes: avg_seed_time = %q, so this page no longer tests anything", got["avg_seed_time"])
	}
}

// An ignored section can hold another one.
func TestIgnoredSectionInsideAnother(t *testing.T) {
	const page = `<div class="a"><div class="b"><dl><dt>Warnings</dt><dd>1</dd></dl></div></div>
		<dl><dt>Invites</dt><dd>2</dd></dl>`
	got := ExtractFromHTML(page, Spec{IgnoreClasses: []string{"a", "b"}})
	if want := map[string]string{"invites": "2"}; !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
