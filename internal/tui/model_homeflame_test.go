package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/Obedience-Corp/festival-installer/internal/app"
)

const flameBody = ")######("

func TestHomeFlameShowsOnlyWhereItFits(t *testing.T) {
	for _, tc := range []struct {
		w, h int
		want bool
	}{
		{48, 18, false},
		{80, 14, false},
		{80, 24, true},
		{100, 24, true},
		{120, 14, false},
		{120, 32, true},
	} {
		m := newModel(Options{Version: "test"})
		m.width, m.height = tc.w, tc.h
		m.status = app.StatusSummary{Action: "managed", Version: "0.3.1", ManagedBinOnPath: true}
		for i := range m.homeMenu() {
			m.cursor = i
			for m.frame = 0; m.frame < 6; m.frame++ {
				out := ansi.Strip(m.View())
				if got := strings.Contains(out, flameBody); got != tc.want {
					t.Fatalf("%dx%d cursor %d frame %d: flame=%v, want %v\n%s", tc.w, tc.h, i, m.frame, got, tc.want, out)
				}
				if lipgloss.Height(out) > tc.h || lipgloss.Width(out) > tc.w {
					t.Fatalf("%dx%d overflow: %dx%d\n%s", tc.w, tc.h, lipgloss.Width(out), lipgloss.Height(out), out)
				}
				if !strings.Contains(out, m.homeMenu()[i].label) {
					t.Fatalf("%dx%d cursor %d: selected label not readable\n%s", tc.w, tc.h, i, out)
				}
			}
		}
	}
}

func TestHomeFlameAnimatesUnlessReduced(t *testing.T) {
	render := func(reduced bool, frame int) string {
		m := newModel(Options{Version: "test"})
		m.width, m.height, m.reduced, m.frame = 80, 24, reduced, frame
		return ansi.Strip(m.View())
	}
	if render(false, 0) == render(false, 3) {
		t.Fatal("home flame does not animate")
	}
	if render(true, 0) != render(true, 3) {
		t.Fatal("home flame moves under reduced motion")
	}
}
