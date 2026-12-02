//go:build container_fs

package app

import (
	"slices"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

// TestIntegrationShimsOpenQuoteHidesMarkers: a quote left open on one line
// runs on to the next lines in bash and zsh, so a marker pair after it is
// text inside a string. The file is declined and left byte for byte, as for
// markers inside a here-document.
func TestIntegrationShimsOpenQuoteHidesMarkers(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			repairOK(t, shell)
			f.appendRC(": it's here <<EOF\n" + shellsetup.ShimBlock(shell, f.shims) + "EOF'\n" + f.pathLine(f.lateBin("grok")))
			before := f.readRC()
			r := repairOK(t, shell)
			if f.readRC() != before {
				t.Fatalf("markers inside an open quote were edited:\n%s", f.readRC())
			}
			if !slices.Contains(f.state().Declined, f.profile) {
				t.Fatalf("not declined: %+v", f.state())
			}
			if c := providerCheck(t, r, "grok"); c.Status != providerShadowed || c.Message != declinedSentence(f.profile) {
				t.Fatalf("grok %+v", c)
			}
		})
	}
}
