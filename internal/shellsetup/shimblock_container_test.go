//go:build container_fs

package shellsetup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type shimShellFixture struct {
	t       *testing.T
	shell   string
	binary  string
	home    string
	real    string
	shim    string
	helper  string
	profile string
	ran     string
}

func newShimShellFixture(t *testing.T, shell string) *shimShellFixture {
	t.Helper()
	binary, err := exec.LookPath(shell)
	if err != nil {
		t.Fatalf("%s is missing from the lane image: %v", shell, err)
	}
	home := t.TempDir()
	f := &shimShellFixture{
		t: t, shell: shell, binary: binary, home: home,
		real: filepath.Join(home, "real"), shim: filepath.Join(home, "shim dir"),
		helper: filepath.Join(home, "helper"), ran: filepath.Join(home, "ran"),
	}
	f.profile = filepath.Join(home, "."+shell+"rc")
	if shell == "fish" {
		f.profile = filepath.Join(home, ".config", "fish", "config.fish")
	}
	for _, dir := range []string{f.real, f.shim, filepath.Dir(f.profile)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range ProviderNames {
		f.stub(filepath.Join(f.real, name), "#!/bin/sh\nprintf '%s\\n' \"$0\" >> "+Quote("sh", f.ran)+"\n")
		f.stub(filepath.Join(f.shim, name), "#!/bin/sh\n# obey-wrap-shim v1\nprintf '%s\\n' \"$0\" >> "+Quote("sh", f.ran)+"\n")
	}
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("PATH", "/usr/bin:/bin")
	if err := os.WriteFile(f.helper, []byte(HeaderWithShims(shell, nil, f.shim)), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := os.Stat(f.ran); err == nil {
			t.Errorf("a provider stub ran: %s", f.ran)
		}
	})
	return f
}

func (f *shimShellFixture) stub(path, body string) {
	f.t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func (f *shimShellFixture) laterPathLine(dir string) string {
	if f.shell == "fish" {
		return "set -gx PATH " + Quote("fish", dir) + " $PATH\n"
	}
	return "export PATH=" + Quote(f.shell, dir) + ":$PATH\n"
}

func (f *shimShellFixture) writeProfile(text string) {
	f.t.Helper()
	if err := os.WriteFile(f.profile, []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *shimShellFixture) resolveCommand(name string) string {
	switch f.shell {
	case "zsh":
		return "whence -p " + name
	case "fish":
		return "command -s " + name
	}
	return "type -P " + name
}

func (f *shimShellFixture) run(args ...string) string {
	f.t.Helper()
	out, err := Run(context.Background(), f.binary, args...)
	if err != nil {
		f.t.Fatalf("%s %q: %v\n%s", f.shell, args, err, out)
	}
	return strings.TrimSpace(out)
}

func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func TestShimBlockWinsOverLaterPathLine(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimShellFixture(t, shell)
			profile := Block(Source(shell, f.helper)) + f.laterPathLine(f.real)
			f.writeProfile(profile)
			if got := lastLine(f.run("-ic", f.resolveCommand("claude"))); got != filepath.Join(f.real, "claude") {
				t.Fatalf("control: the later PATH line did not shadow the shim; claude resolves to %q", got)
			}
			next, err := EnsureMarkedAtEnd(profile, ShimBegin, ShimEnd, ShimBlock(shell, f.shim))
			if err != nil {
				t.Fatal(err)
			}
			f.writeProfile(next)
			if got := lastLine(f.run("-ic", f.resolveCommand("claude"))); got != filepath.Join(f.shim, "claude") {
				t.Fatalf("with the shim block claude resolves to %q", got)
			}
		})
	}
}

func TestShimBlockIsInteractiveOnly(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimShellFixture(t, shell)
			f.writeProfile(f.laterPathLine(f.real) + ShimBlock(shell, f.shim))
			source := ". " + Quote(shell, f.profile) + "; "
			if shell == "fish" {
				source = "source " + Quote(shell, f.profile) + "; "
			}
			if got := lastLine(f.run("-c", source+f.resolveCommand("claude"))); got != filepath.Join(f.real, "claude") {
				t.Fatalf("non-interactive shell took the shim block: %q", got)
			}
			if got := lastLine(f.run("-ic", f.resolveCommand("claude"))); got != filepath.Join(f.shim, "claude") {
				t.Fatalf("interactive shell skipped the shim block: %q", got)
			}
		})
	}
}

func probeHelperFunctions(shell string) string {
	if shell == "fish" {
		return "function cgo\n true\nend\nfunction fgo\n true\nend\n"
	}
	return "cgo() { :; }\nfgo() { :; }\n"
}

func TestProbeShimsResolvesWithoutRunningProviders(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimShellFixture(t, shell)
			own := "claude() { command claude \"$@\"; }\nalias codex='codex --x'\n"
			if shell == "fish" {
				own = "function claude\n command claude $argv\nend\nfunction codex\n command codex $argv --x\nend\n"
			}
			f.writeProfile(f.laterPathLine(f.real) + Block(Source(shell, f.helper)) + probeHelperFunctions(shell) + own)
			nonce := "nonce" + shell
			out := f.run("-ic", ProbeShims(shell, []string{"cgo", "fgo"}, ProviderNames, nonce))
			if !strings.Contains(out, "FESTIVAL_INTEGRATION_READY") {
				t.Fatalf("probe did not finish:\n%s", out)
			}
			res := ParseProbe(out, nonce)
			codexKind := "alias"
			if shell == "fish" {
				codexKind = "function"
			}
			want := map[string]string{"claude": "function", "codex": codexKind, "grok": ""}
			for name, kind := range want {
				p := res.Providers[name]
				if p.Kind != kind || p.First != filepath.Join(f.shim, name) {
					t.Fatalf("%s: %+v, want kind %q first %q", name, p, kind, filepath.Join(f.shim, name))
				}
			}
			if def := res.Providers["claude"].Definition; !strings.Contains(def, "command claude") || !strings.Contains(def, "\n") || strings.Contains(def, DefinitionLineBreak) {
				t.Fatalf("claude definition lost its line breaks or its command: %q", def)
			}
			if len(res.SearchDirs) == 0 || res.SearchDirs[0] != f.shim {
				t.Fatalf("search dirs %q", res.SearchDirs)
			}
		})
	}
}

func TestProbeShimsMissingToolPrintsEmptyPath(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimShellFixture(t, shell)
			for _, dir := range []string{f.real, f.shim} {
				if err := os.Remove(filepath.Join(dir, "codex")); err != nil {
					t.Fatal(err)
				}
			}
			f.writeProfile(Block(Source(shell, f.helper)) + probeHelperFunctions(shell))
			nonce := "missing" + shell
			out := f.run("-ic", ProbeShims(shell, []string{"cgo", "fgo"}, ProviderNames, nonce))
			res := ParseProbe(out, nonce)
			if !res.Ready {
				t.Fatalf("a missing tool aborted the probe:\n%s", out)
			}
			if p := res.Providers["codex"]; p.First != "" || p.Kind != "" {
				t.Fatalf("codex %+v", p)
			}
			if p := res.Providers["claude"]; p.First != filepath.Join(f.shim, "claude") {
				t.Fatalf("claude %+v", p)
			}
		})
	}
}

func TestShimBlockSafeWhenDirectoryMissing(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimShellFixture(t, shell)
			missing := filepath.Join(f.home, "no shim dir")
			f.writeProfile(f.laterPathLine(f.real) + ShimBlock(shell, missing))
			out := f.run("-ic", f.resolveCommand("claude")+"; echo started-ok")
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if len(lines) < 2 || strings.TrimSpace(lines[len(lines)-2]) != filepath.Join(f.real, "claude") || lastLine(out) != "started-ok" {
				t.Fatalf("shell with a missing shim directory: %q", out)
			}
		})
	}
}

func pathCommand(shell string) string {
	if shell == "fish" {
		return "string join : $PATH"
	}
	return "printf '%s\\n' \"$PATH\""
}

func TestShimBlockIdempotentAcrossNestedStarts(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimShellFixture(t, shell)
			f.writeProfile(ShimBlock(shell, f.shim))
			source := ". " + Quote(shell, f.profile) + "; "
			if shell == "fish" {
				source = "source " + Quote(shell, f.profile) + "; "
			}
			inner := f.binary + " -ic " + Quote(shell, source+pathCommand(shell))
			for _, script := range []string{pathCommand(shell), source + pathCommand(shell), inner} {
				path := lastLine(f.run("-ic", script))
				entries := strings.Split(path, ":")
				count := 0
				for _, e := range entries {
					if e == f.shim {
						count++
					}
				}
				if count != 1 || entries[0] != f.shim {
					t.Fatalf("%q: PATH %q has the shim directory %d times or not first", script, path, count)
				}
			}
		})
	}
}

// TestShimBlockIsPOSIX runs the bash/zsh block text in a plain POSIX sh, which
// also reads .profile when bash has no .bash_profile.
func TestShimBlockIsPOSIX(t *testing.T) {
	f := newShimShellFixture(t, "bash")
	block := filepath.Join(f.home, "block.sh")
	if err := os.WriteFile(block, []byte(f.laterPathLine(f.real)+ShimBlock("sh", f.shim)), 0o600); err != nil {
		t.Fatal(err)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{"-ic": filepath.Join(f.shim, "claude"), "-c": filepath.Join(f.real, "claude")} {
		out, err := Run(context.Background(), sh, args, ". "+Quote("sh", block)+"; command -v claude")
		if err != nil || lastLine(out) != want {
			t.Fatalf("sh %s: %q %v, want %s", args, out, err, want)
		}
	}
}

// TestShimBlockGlobCharactersInDirectory: a shim directory whose name holds
// glob characters must remove only itself from PATH, never a look-alike.
func TestShimBlockGlobCharactersInDirectory(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimShellFixture(t, shell)
			globDir := filepath.Join(f.home, "s*h?[i]m")
			lookAlike := filepath.Join(f.home, "sXhY[i]m")
			for _, dir := range []string{globDir, lookAlike} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			f.stub(filepath.Join(globDir, "claude"), "#!/bin/sh\n# obey-wrap-shim v1\n")
			profile := f.laterPathLine(lookAlike) + f.laterPathLine(globDir) + f.laterPathLine(f.real) + ShimBlock(shell, globDir)
			f.writeProfile(profile)
			path := lastLine(f.run("-ic", pathCommand(shell)))
			entries := strings.Split(path, ":")
			count, look := 0, 0
			for _, e := range entries {
				if e == globDir {
					count++
				}
				if e == lookAlike {
					look++
				}
			}
			if entries[0] != globDir || look != 1 || shell == "fish" && count != 1 {
				t.Fatalf("PATH %q: glob directory first=%v count=%d, look-alike count=%d", path, entries[0] == globDir, count, look)
			}
			if got := lastLine(f.run("-ic", f.resolveCommand("claude"))); got != filepath.Join(globDir, "claude") {
				t.Fatalf("claude resolves to %q", got)
			}
		})
	}
}

// TestShimBlockApostropheDirectory: the installer does not write the block
// for such a path (obey refuses it), but its quoting is right in each shell.
func TestShimBlockApostropheDirectory(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			f := newShimShellFixture(t, shell)
			dir := filepath.Join(f.home, "o'brien shims")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			f.stub(filepath.Join(dir, "claude"), "#!/bin/sh\n# obey-wrap-shim v1\n")
			f.writeProfile(f.laterPathLine(f.real) + ShimBlock(shell, dir))
			if got := lastLine(f.run("-ic", f.resolveCommand("claude"))); got != filepath.Join(dir, "claude") {
				t.Fatalf("claude resolves to %q", got)
			}
		})
	}
}
