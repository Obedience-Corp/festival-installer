//go:build container_fs

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

// The blocks below are copied from 004/01's recorded installer runs
// (logs/02/installer_runs/*.diff, Codex 0.172.0 and Grok 1.0.97 on Linux,
// observed in containers). Nothing here runs a provider installer.

func codexInstallerBlock(home string) string {
	return "\n# >>> Codex installer >>>\nexport PATH=\"" + filepath.Join(home, ".local", "bin") + ":$PATH\"\n# <<< Codex installer <<<\n"
}

func grokInstallerBlock(shell string) string {
	switch shell {
	case "fish":
		return "\n# >>> grok installer >>>\nfish_add_path $HOME/.grok/bin\n# <<< grok installer <<<\n"
	case "zsh":
		return "\n# >>> grok installer >>>\nexport PATH=\"$HOME/.grok/bin:$PATH\"\nfpath=(~/.grok/completions/zsh $fpath)\nautoload -Uz compinit && compinit -C\n# <<< grok installer <<<\n"
	}
	return "\n# >>> grok installer >>>\nexport PATH=\"$HOME/.grok/bin:$PATH\"\n[[ -r \"$HOME/.grok/completions/bash/grok.bash\" ]] && source \"$HOME/.grok/completions/bash/grok.bash\"\n# <<< grok installer <<<\n"
}

func repairOK(t *testing.T, shell string) IntegrationReport {
	t.Helper()
	r, err := ReconcileIntegrations(context.Background(), IntegrationOptions{Shell: shell})
	if err != nil || !r.Ready {
		t.Fatalf("repair: %+v %v", r, err)
	}
	return r
}

func assertOursLast(t *testing.T, f *shimFixture, block string) {
	t.Helper()
	text := f.readRC()
	at := strings.Index(text, block)
	if at < 0 || at > strings.Index(text, shellsetup.ShimBegin) || !strings.HasSuffix(text, shellsetup.ShimBlock(f.shell, f.shims)) || strings.Count(text, shellsetup.ShimBegin) != 1 {
		t.Fatalf("installer block not kept above Festival's shim block:\n%s", text)
	}
}

func TestIntegrationShimsProviderInstallerBlock_codex(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimFixture(t, shell, shimObeySupported)
			repairOK(t, shell)
			local := filepath.Join(f.home, ".local", "bin")
			f.provider(local, "codex")
			f.provider(local, "claude")
			block := codexInstallerBlock(f.home)
			f.appendRC(block)
			for _, name := range []string{"codex", "claude"} {
				if got := f.resolve(name); got != filepath.Join(local, name) {
					t.Fatalf("control: %s resolves to %q before the repair", name, got)
				}
			}
			r := repairOK(t, shell)
			for _, name := range []string{"codex", "claude"} {
				if c := providerCheck(t, r, name); c.Status != providerReordered || c.Shadow != local {
					t.Fatalf("%s %+v", name, c)
				}
			}
			if c := providerCheck(t, r, "grok"); c.Status != providerReady {
				t.Fatalf("grok %+v", c)
			}
			assertOursLast(t, f, block)
			if again := repairOK(t, shell); again.Changed {
				t.Fatalf("second repair changed something: %+v", again)
			}
		})
	}
}

func TestIntegrationShimsProviderInstallerBlock_codexFish(t *testing.T) {
	t.Run("fish", func(t *testing.T) {
		f := newShimFixture(t, "fish", shimObeySupported)
		repairOK(t, "fish")
		local := filepath.Join(f.home, ".local", "bin")
		f.provider(local, "codex")
		f.provider(local, "claude")
		dotProfile := filepath.Join(f.home, ".profile")
		f.write(dotProfile, codexInstallerBlock(f.home))
		before := f.readRC()
		r := repairOK(t, "fish")
		if r.Changed || f.readRC() != before || strings.Contains(before, shellsetup.ShimBegin) {
			t.Fatalf("fish profile changed for a .profile edit: %+v", r)
		}
		for _, name := range []string{"codex", "claude"} {
			if c := providerCheck(t, r, name); c.Status != providerReady {
				t.Fatalf("%s %+v", name, c)
			}
		}
	})
}

func grokFixture(t *testing.T, shell string) (*shimFixture, string, string) {
	t.Helper()
	f := newShimFixture(t, shell, shimObeySupported)
	repairOK(t, shell)
	dir := filepath.Join(f.home, ".grok", "bin")
	f.provider(dir, "grok")
	block := grokInstallerBlock(shell)
	f.appendRC(block)
	if got := f.resolve("grok"); got != filepath.Join(dir, "grok") {
		t.Fatalf("control: grok resolves to %q before the repair", got)
	}
	r := repairOK(t, shell)
	if c := providerCheck(t, r, "grok"); c.Status != providerReordered || c.Shadow != dir {
		t.Fatalf("grok %+v", c)
	}
	assertOursLast(t, f, block)
	return f, dir, block
}

func TestIntegrationShimsProviderInstallerBlock_grok(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f, _, _ := grokFixture(t, shell)
			if got := f.resolve("grok"); got != f.shimPath("grok") {
				t.Fatalf("grok resolves to %q after the repair", got)
			}
		})
	}
}

func TestIntegrationShimsGrokReinstallShadowsAgain(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f, dir, block := grokFixture(t, shell)
			size := len(f.readRC())
			for i := 0; i < 3; i++ {
				text := f.readRC()
				f.writeRCOnly(strings.Replace(text, block, "", 1) + block)
				r := repairOK(t, shell)
				if c := providerCheck(t, r, "grok"); !r.Changed || c.Status != providerReordered || c.Shadow != dir {
					t.Fatalf("re-run %d: %+v", i, r)
				}
				assertOursLast(t, f, block)
				if len(f.readRC()) != size {
					t.Fatalf("re-run %d: the profile grew from %d to %d bytes", i, size, len(f.readRC()))
				}
			}
			r := repairOK(t, shell)
			if c := providerCheck(t, r, "grok"); r.Changed || c.Status == providerReordered {
				t.Fatalf("a repair with no grok re-run: %+v", r)
			}
		})
	}
}

// TestIntegrationShimsCodexZprofileShape is script_source evidence only: the
// Codex installer on macOS writes .zprofile (004/01 F02-12, read from source,
// not run on a Mac). A zsh login shell reads .zprofile before .zshrc, so the
// helper in .zshrc still puts the shim first.
func TestIntegrationShimsCodexZprofileShape(t *testing.T) {
	t.Run("zsh", func(t *testing.T) {
		f := newShimFixture(t, "zsh", shimObeySupported)
		local := filepath.Join(f.home, ".local", "bin")
		f.provider(local, "codex")
		f.provider(local, "claude")
		zprofile := filepath.Join(f.home, ".zprofile")
		block := "\n# >>> Codex installer >>>\nexport PATH=\"$HOME/.local/bin:$PATH\"\n# <<< Codex installer <<<\n"
		f.write(zprofile, block)
		r := repairOK(t, "zsh")
		for _, name := range []string{"codex", "claude"} {
			if c := providerCheck(t, r, name); c.Status != providerReady {
				t.Fatalf("%s %+v", name, c)
			}
		}
		if f.read(zprofile) != block || strings.Contains(f.readRC(), shellsetup.ShimBegin) {
			t.Fatal(".zprofile changed or a shim block was written")
		}
		if _, err := os.Stat(f.statePath()); !os.IsNotExist(err) {
			t.Fatalf("state written without a block: %v", err)
		}
	})
}
