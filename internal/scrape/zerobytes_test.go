package scrape

import (
	"strings"
	"testing"
)

// A size written without a space ("0B") is still a size. Rejecting it sent
// the field to the broad fallback, which took the next row's text instead.
func TestZeroByteSizesAreRead(t *testing.T) {
	const page = `<html><body>
		<div class="bar">
			<a href="/user.php?id=1#uploaded" title="Uploaded"><span>2.00GiB</span></a>
			<a href="/user.php?id=1#downloaded" title="Downloaded"><span>0B</span></a>
			<span title="Buffer">12B</span>
		</div>
		<table>
			<tr><td>Downloaded</td></tr>
			<tr><td>Uploaded 2.00GiB - Daily: 2.00GiB</td></tr>
		</table>
	</body></html>`
	got := ExtractFromHTML(page, Spec{})
	for field, want := range map[string]string{"uploaded": "2.00GiB", "downloaded": "0B", "buffer": "12B"} {
		if got[field] != want {
			t.Errorf("%s = %q, want %q", field, got[field], want)
		}
	}
}

func TestSizeUnits(t *testing.T) {
	for v, want := range map[string]bool{
		"0B": true, "0 B": true, "12B": true, "1.50GiB": true, "3 TB": true, "2.00GiB - Daily: 2.00GiB": true,
		"0Bytes": false, "Bytes": false, "12": false, "B12": false, "": false,
	} {
		if got := sizeUnitRe.MatchString(v); got != want {
			t.Errorf("sizeUnitRe(%q) = %v, want %v", v, got, want)
		}
	}
}

// The fallback reads the text after a label, so it must not take another
// label's row for a size.
func TestFallbackSkipsAnotherLabelsRow(t *testing.T) {
	const page = `<html><body><table>
		<tr><td>Downloaded</td></tr>
		<tr><td>Uploaded 2.00GiB - Daily: 2.00GiB</td></tr>
	</table></body></html>`
	for _, row := range []string{"Uploaded 2.00GiB - Daily: 2.00GiB", "Uploaded: 2.00GiB"} {
		page := strings.Replace(page, "Uploaded 2.00GiB - Daily: 2.00GiB", row, 1)
		if got := ExtractFromHTML(page, Spec{}); got["downloaded"] != "" {
			t.Errorf("%q: downloaded = %q, want nothing", row, got["downloaded"])
		}
	}
}
