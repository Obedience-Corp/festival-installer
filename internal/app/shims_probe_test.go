package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNamesAbsoluteProvider(t *testing.T) {
	cases := []struct {
		name, def string
		want      bool
	}{
		{"claude", `claude () { /home/u/.claude/local/claude "$@"; }`, true},
		{"claude", `alias claude='/home/u/.claude/local/claude'`, true},
		{"claude", `alias claude='~/.claude/local/claude --x'`, true},
		{"codex", `codex () { command /opt/homebrew/bin/codex "$@"; }`, true},
		{"grok", `alias grok=$HOME/.grok/bin/grok`, true},
		{"grok", `alias grok="${HOME}/.grok/bin/grok"`, true},
		{"claude", `# Defined via source function claude --wraps=/home/u/.claude/local/claude --description 'alias claude /home/u/.claude/local/claude'   /home/u/.claude/local/claude $argv end`, true},
		{"claude", `claude () { command claude "$@"; }`, false},
		{"claude", `alias claude='claude --model x'`, false},
		{"claude", `alias cc=claude`, false},
		{"claude", `claude () { cd /w/claude-notes; command claude; }`, false},
		{"claude", `claude () { /opt/bin/claude2 "$@"; }`, false},
		{"claude", ``, false},
	}
	for _, tc := range cases {
		if got := namesAbsoluteProvider(tc.def, tc.name); got != tc.want {
			t.Errorf("%s %q: got %v, want %v", tc.name, tc.def, got, tc.want)
		}
	}
}

type fakeShimFS struct {
	exec   map[string]bool
	marker map[string]bool
}

func (f fakeShimFS) fs() shimFS {
	return shimFS{
		Executable: func(p string) bool { return f.exec[p] },
		HasMarker:  func(p string) bool { return f.marker[p] },
		Resolve:    func(p string) string { return strings.TrimSuffix(p, "/") },
		Expand:     func(p string) string { return strings.Replace(p, "~/", "/h/", 1) },
	}
}

func TestClassifyProvider(t *testing.T) {
	const shim = "/h/shims"
	base := fakeShimFS{
		exec:   map[string]bool{"/h/shims/claude": true, "/h/real/claude": true, "/h/late/claude": true, "/h/other/claude": true},
		marker: map[string]bool{"/h/shims/claude": true, "/h/other/claude": true},
	}
	dirs := []string{"/h/shims", "/h/real", "/usr/bin"}
	cases := []struct {
		label  string
		facts  providerFacts
		fsys   fakeShimFS
		status string
		winner string
		own    bool
	}{
		{"marker file elsewhere only", providerFacts{Name: "claude", First: "/h/shims/claude", Dirs: []string{"/h/shims", "/h/other"}}, base, providerNotInstalled, "", false},
		{"relative entry skipped", providerFacts{Name: "claude", First: "/h/shims/claude", Dirs: []string{"/h/shims", "h/real"}}, base, providerNotInstalled, "", false},
		{"R06a absolute function", providerFacts{Name: "claude", Kind: "function", Definition: `claude () { /h/real/claude "$@"; }`, First: "/h/shims/claude", Dirs: dirs}, base, providerAbsolute, "", true},
		{"R06b absolute alias", providerFacts{Name: "claude", Kind: "alias", Definition: `alias claude='/h/real/claude'`, First: "/h/shims/claude", Dirs: dirs}, base, providerAbsolute, "", true},
		{"R06b fish alias function", providerFacts{Name: "claude", Kind: "function", Definition: `function claude --wraps=/h/real/claude --description 'alias claude /h/real/claude'   /h/real/claude $argv end`, First: "/h/shims/claude", Dirs: dirs}, base, providerAbsolute, "", true},
		{"R01 shim first", providerFacts{Name: "claude", First: "/h/shims/claude", Dirs: dirs}, base, providerReady, "", false},
		{"function wrapped", providerFacts{Name: "claude", Kind: "function", Definition: `claude () { command claude "$@"; }`, First: "/h/shims/claude", Dirs: dirs}, base, providerWrapped, "", true},
		{"R03 alias to bare name", providerFacts{Name: "claude", Kind: "alias", Definition: `alias claude='claude --x'`, First: "/h/shims/claude", Dirs: dirs}, base, providerWrapped, "", true},
		{"R07 later directory first", providerFacts{Name: "claude", First: "/h/late/claude", Dirs: []string{"/h/late", "/h/shims", "/h/real"}}, base, providerShadowed, "/h/late", false},
		{"nothing resolved but a real binary", providerFacts{Name: "claude", Dirs: dirs}, base, providerShadowed, "", false},
		{"shim directory spelled with a slash", providerFacts{Name: "claude", First: "/h/shims/claude", Dirs: []string{"/h/shims/", "/h/real"}}, base, providerReady, "", false},
		{"legacy alias only, nothing on PATH", providerFacts{Name: "claude", Kind: "alias", Definition: `alias claude='~/real/claude'`, First: "/h/shims/claude", Dirs: []string{"/h/shims"}}, base, providerAbsolute, "", true},
		{"alias to a missing absolute path and nothing installed", providerFacts{Name: "claude", Kind: "alias", Definition: `alias claude='/nowhere/claude'`, First: "/h/shims/claude", Dirs: []string{"/h/shims"}}, base, providerNotInstalled, "", true},
		{"alias that runs npx", providerFacts{Name: "claude", Kind: "alias", Definition: `alias claude='npx @anthropic-ai/claude-code'`, First: "/h/shims/claude", Dirs: dirs}, base, providerAbsolute, "", true},
		{"alias to another name", providerFacts{Name: "claude", Kind: "alias", Definition: `claude=myclaude`, First: "/h/shims/claude", Dirs: dirs}, base, providerAbsolute, "", true},
		{"fish alias that runs npx", providerFacts{Name: "claude", Kind: "function", Definition: "# Defined via `source`\nfunction claude --wraps='npx x' --description 'alias claude npx x'\n  npx x $argv\n        \nend", First: "/h/shims/claude", Dirs: dirs}, base, providerAbsolute, "", true},
		{"function built from a variable", providerFacts{Name: "claude", Kind: "function", Definition: `claude () { "$CLAUDE_BIN" "$@"; }`, First: "/h/shims/claude", Dirs: dirs}, base, providerAbsolute, "", true},
		{"zsh alias to the bare name", providerFacts{Name: "claude", Kind: "alias", Definition: `claude='claude --model x'`, First: "/h/shims/claude", Dirs: dirs}, base, providerWrapped, "", true},
		{"definition longer than the probe reads", providerFacts{Name: "claude", Kind: "function", Truncated: true, Definition: `claude () { local a=1; `, First: "/h/shims/claude", Dirs: dirs}, base, providerUnclassified, "", true},
		{"long definition but shadowed: shadowing is decided first", providerFacts{Name: "claude", Kind: "function", Truncated: true, Definition: `claude () { local a=1; `, First: "/h/late/claude", Dirs: []string{"/h/late", "/h/shims", "/h/real"}}, base, providerShadowed, "/h/late", true},
		{"fish function calling command", providerFacts{Name: "claude", Kind: "function", Definition: "# Defined in config.fish @ line 1\nfunction claude\n    command claude $argv;\nend", First: "/h/shims/claude", Dirs: dirs}, base, providerWrapped, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			got := classifyProvider(tc.facts, shim, tc.fsys.fs())
			if got.Status != tc.status || got.Winner != tc.winner || got.Own != tc.own || got.Resolved != tc.facts.First {
				t.Fatalf("got %+v, want status %s winner %q own %v", got, tc.status, tc.winner, tc.own)
			}
			if tc.status == providerAbsolute && strings.HasPrefix(tc.label, "R06") && got.Token != "/h/real/claude" {
				t.Fatalf("token %q", got.Token)
			}
		})
	}
}

func TestFindShadowLine(t *testing.T) {
	main := "# >>> festival shell integration >>>\n# Managed by Festival setup.\nsource x\n# <<< festival shell integration <<<\n"
	before := "export PATH=/home/u/late:$PATH\n"
	after := "# export PATH=/home/u/late:$PATH\n\nexport TOKEN=secret\nexport PATH=$HOME/late:$PATH\n"
	text := before + main + after
	from := len(before) + len(main)
	if got := findShadowLine(text, from, "/home/u/late", "/home/u"); got != 9 {
		t.Fatalf("line %d, want 9", got)
	}
	for _, form := range []string{"/home/u/late", "${HOME}/late", "~/late"} {
		text := main + "PATH=" + form + ":$PATH\n"
		if got := findShadowLine(text, len(main), "/home/u/late", "/home/u"); got != 5 {
			t.Fatalf("%s: line %d, want 5", form, got)
		}
	}
	if got := findShadowLine(before+main, len(before)+len(main), "/home/u/late", "/home/u"); got != 0 {
		t.Fatalf("a line before the block was returned: %d", got)
	}
	if got := findShadowLine(text, from, "", "/home/u"); got != 0 {
		t.Fatalf("empty dir gave %d", got)
	}
}

func TestProviderCheckMessages(t *testing.T) {
	saved := providerNames
	providerNames = []string{"claude"}
	t.Cleanup(func() { providerNames = saved })
	shadow := map[string]providerState{"claude": {Status: providerShadowed, Resolved: "/h/late/claude", Winner: "/h/late"}}
	cases := []struct {
		label         string
		rep           providerReport
		before, after map[string]providerState
		status        string
		repairable    bool
		undo, message string
	}{
		{"ready", providerReport{Shell: "zsh", ShellPath: "/bin/zsh"}, nil, map[string]providerState{"claude": {Status: providerReady}}, providerReady, false, "",
			"claude starts under obey in zsh."},
		{"wrapped", providerReport{Shell: "zsh"}, nil, map[string]providerState{"claude": {Status: providerWrapped, Own: true}}, providerWrapped, false, "",
			"Your own claude command in zsh still runs, and the agent it starts is wrapped by obey."},
		{"absolute", providerReport{Shell: "bash"}, nil, map[string]providerState{"claude": {Status: providerAbsolute, Token: "~/.claude/local/claude"}}, providerAbsolute, false, "",
			"Your own claude command in bash runs ~/.claude/local/claude directly, so Festival cannot wrap it. To start it under obey: obey wrap claude."},
		{"not installed", providerReport{Shell: "bash"}, nil, map[string]providerState{"claude": {Status: providerNotInstalled}}, providerNotInstalled, false, "",
			"claude is not installed on this machine. Festival wraps it once it is."},
		{"reordered with line", providerReport{Profile: "/h/.zshrc", Written: []string{"/h/.zshrc"}, Evidence: map[string]shadowEvidence{"claude": {File: "/h/.zshrc", Line: 31, Dir: "/h/late"}}}, shadow, map[string]providerState{"claude": {Status: providerReady}}, providerReordered, false, undoKeepPathOrder,
			"Festival put its provider PATH line at the end of /h/.zshrc so typed claude runs under obey. Line 31 of /h/.zshrc put /h/late ahead of it. To undo: `festival setup integrations --keep-path-order`."},
		{"reordered without line", providerReport{Written: []string{"/h/.bashrc", "/h/.bash_profile"}}, map[string]providerState{"claude": {Status: providerShadowed}}, map[string]providerState{"claude": {Status: providerReady}}, providerReordered, false, undoKeepPathOrder,
			"Festival put its provider PATH line at the end of /h/.bashrc, /h/.bash_profile so typed claude runs under obey. A line the installer could not locate (a file your startup sources, or a shell hook) put another directory ahead of it. To undo: `festival setup integrations --keep-path-order`."},
		{"shadowed after block", providerReport{Profile: "/h/.zshrc", Written: []string{"/h/.zshrc"}}, shadow, shadow, providerShadowed, false, "",
			"claude still resolves to /h/late/claude. Festival's provider PATH line is already at the end of /h/.zshrc, so something that runs after it (a login file, a file your startup sources, or a shell hook) puts /h/late first. To start it under obey anyway: obey wrap claude. To turn provider wrapping off: `festival setup integrations --disable`."},
		{"check would fix", providerReport{Profile: "/h/.zshrc", WouldFix: true}, shadow, shadow, providerShadowed, true, "",
			"claude resolves to /h/late/claude, ahead of Festival's provider PATH line. Repair will put that line at the end of /h/.zshrc so typed claude runs under obey."},
		{"declined", providerReport{Declined: "/h/.zshrc"}, shadow, shadow, providerShadowed, false, undoEnable,
			"You removed Festival's provider PATH line from /h/.zshrc. To let Festival keep it first again: `festival setup integrations --enable`. To turn provider wrapping off: `festival setup integrations --disable`."},
		{"keep path order", providerReport{KeepOrder: true}, shadow, shadow, providerShadowed, false, undoEnable,
			"You asked Festival to keep your PATH order, so typed claude resolves to /h/late/claude, not to Festival's shim. To let Festival keep its provider PATH line first again: `festival setup integrations --enable`. To turn provider wrapping off: `festival setup integrations --disable`."},
		{"moved but the definition never runs the name", providerReport{Shell: "bash", Profile: "/h/.zshrc", Written: []string{"/h/.zshrc"}}, shadow, map[string]providerState{"claude": {Status: providerAbsolute, Token: "npx", Own: true}}, providerAbsolute, false, "",
			"Your own claude command in bash runs npx directly, so Festival cannot wrap it. To start it under obey: obey wrap claude."},
		{"read-only", providerReport{Profile: "/h/.zshrc", Unwritable: []string{"/h/.zshrc (it is read-only)"}}, shadow, shadow, providerShadowed, false, "",
			"claude resolves to /h/late/claude, ahead of Festival's provider PATH line. Festival did not change /h/.zshrc (it is read-only). To start it under obey anyway: obey wrap claude. To turn provider wrapping off: `festival setup integrations --disable`."},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			checks := providerChecksFor(tc.rep, tc.before, tc.after)
			if len(checks) != 1 {
				t.Fatalf("checks %+v", checks)
			}
			c := checks[0]
			if c.ID != "provider_wrapper" || c.Provider != "claude" || c.Status != tc.status || c.Repairable != tc.repairable || c.Undo != tc.undo || c.Message != tc.message {
				t.Fatalf("got %+v\nwant status %s repairable %v undo %q\nmessage %q", c, tc.status, tc.repairable, tc.undo, tc.message)
			}
			if strings.Contains(c.Message, "export") || strings.Contains(c.Message, "secret") {
				t.Fatalf("message carries startup text: %q", c.Message)
			}
		})
	}
}

func TestShimStateKeepsUnknownKeys(t *testing.T) {
	in := `{"schema_version":1,"written":["/a"],"notified_wrapped":["claude"],"future":{"x":1}}`
	var st shimState
	if err := json.Unmarshal([]byte(in), &st); err != nil {
		t.Fatal(err)
	}
	st.Declined = []string{"/b"}
	out, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]json.RawMessage
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"notified_wrapped": `["claude"]`, "future": `{"x":1}`, "written": `["/a"]`, "declined": `["/b"]`, "schema_version": `1`} {
		if string(back[key]) != want {
			t.Fatalf("%s = %s, want %s (all: %s)", key, back[key], want, out)
		}
	}
	var future shimState
	if err := json.Unmarshal([]byte(`{"schema_version":2}`), &future); err != nil || future.SchemaVersion != 2 {
		t.Fatalf("schema 2 not read as 2: %+v %v", future, err)
	}
}

func TestMergeProbeStates(t *testing.T) {
	order := []string{providerNotInstalled, providerReady, providerWrapped, providerUnclassified, providerShadowed, providerAbsolute}
	for i, a := range order {
		for j, b := range order {
			for _, ownA := range []bool{false, true} {
				first := map[string]providerState{"grok": {Status: a, Own: ownA, Winner: "first"}}
				second := map[string]providerState{"grok": {Status: b, Winner: "second"}}
				got := mergeProbeStates(mergeProbeStates(nil, first), second)["grok"]
				want, wantFrom := a, "first"
				if j > i {
					want, wantFrom = b, "second"
				}
				if got.Status != want || got.Winner != wantFrom || got.Own != ownA {
					t.Errorf("login %s (own %v) + non-login %s: got %+v, want %s from the %s start", a, ownA, b, got, want, wantFrom)
				}
			}
		}
	}
	nonLoginOwn := mergeProbeStates(mergeProbeStates(nil, map[string]providerState{"claude": {Status: providerReady}}), map[string]providerState{"claude": {Status: providerReady, Own: true}})
	if !nonLoginOwn["claude"].Own {
		t.Fatal("own_definition seen only in the non-login start was dropped")
	}
	if modes := probeModes("linux", "bash"); len(modes) != 2 || modes[0] != "-ic" || modes[1] != "-lic" {
		t.Fatalf("linux bash probe modes %q: the non-login start Linux terminals use runs first", modes)
	}
	if modes := probeModes("darwin", "bash"); len(modes) != 2 || modes[0] != "-lic" || modes[1] != "-ic" {
		t.Fatalf("darwin bash probe modes %q: the login start macOS terminals use runs first", modes)
	}
	for _, shell := range []string{"zsh", "fish"} {
		for _, goos := range []string{"linux", "darwin"} {
			if modes := probeModes(goos, shell); len(modes) != 1 || modes[0] != "-lic" {
				t.Fatalf("%s %s probe modes %q", goos, shell, modes)
			}
		}
	}
}

func TestOrderedModes(t *testing.T) {
	cases := []struct {
		modes     []string
		unchecked string
		want      string
	}{
		{[]string{"-ic", "-lic"}, "", "-ic,-lic"},
		{[]string{"-ic", "-lic"}, "-lic", "-lic,-ic"},
		{[]string{"-ic", "-lic"}, "-ic", "-ic,-lic"},
		{[]string{"-lic"}, "-ic", "-lic"},
	}
	for _, tc := range cases {
		if got := strings.Join(orderedModes(tc.modes, tc.unchecked), ","); got != tc.want {
			t.Errorf("%v unchecked %q: %s, want %s", tc.modes, tc.unchecked, got, tc.want)
		}
	}
}
