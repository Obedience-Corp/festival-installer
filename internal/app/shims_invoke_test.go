package app

import "testing"

// The definitions are written the way the probe reads them back: bash
// `typeset -f` (one command per line, `;` added, comments dropped), zsh
// `typeset -f` (newline and tab only), fish `functions` (source text with its
// header comment), and `alias` output.
func TestDefinitionInvocation(t *testing.T) {
	cases := []struct {
		label, def string
		want       invocation
	}{
		{"reviewer alias echoes the name", `alias claude='echo claude is disabled'`, invocationUnknown},
		{"reviewer function echoes the name, bash", "claude () \n{ \n    echo \"claude not installed\"\n}", invocationUnknown},
		{"reviewer function echoes the name, zsh", "claude () {\n\techo \"claude not installed\"\n}", invocationUnknown},
		{"reviewer function echoes the name, fish", "# Defined in /h/.config/fish/config.fish @ line 1\nfunction claude\n    echo \"claude not installed\"\nend", invocationUnknown},
		{"name only inside a double-quoted string", "claude () \n{ \n    notify \"claude is starting\"\n}", invocationUnknown},
		{"name only inside a single-quoted string", "claude () \n{ \n    notify 'claude is starting'\n}", invocationUnknown},
		{"name as an argument", `alias claude='open -a claude'`, invocationUnknown},
		{"name only in an alias comment", `alias claude='other --x # claude'`, invocationUnknown},
		{"name only in a fish comment", "# Defined in /h/.config/fish/config.fish @ line 1\nfunction claude\n    # claude itself is not used\n    other $argv\nend", invocationUnknown},
		{"printf of the name", `claude=printf\ claude`, invocationUnknown},
		{"name in a pipeline, first", "claude () \n{ \n    command claude \"$@\" | tee /tmp/log\n}", invocationUnknown},
		{"name in a pipeline, last", `alias claude='cat prompt | claude'`, invocationUnknown},
		{"stderr redirected", "claude () \n{ \n    command claude \"$@\" 2> /dev/null\n}", invocationUnknown},
		{"stdout redirected", `alias claude='claude >log'`, invocationUnknown},
		{"backgrounded", `alias claude='claude &'`, invocationUnknown},
		{"inside a command substitution", "claude () \n{ \n    echo \"$(claude --version)\"\n}", invocationUnknown},
		{"inside backticks", "claude () \n{ \n    x=`claude --version`\n}", invocationUnknown},
		{"inside a fish command substitution", "# Defined in /h/c.fish @ line 1\nfunction claude\n    echo (claude --version)\nend", invocationUnknown},
		{"inside a subshell", "claude () \n{ \n    ( claude )\n}", invocationUnknown},
		{"command -v prints, never runs", `alias claude='command -v claude'`, invocationUnknown},
		{"builtin never runs a PATH command", "claude () \n{ \n    builtin claude\n}", invocationUnknown},
		{"PATH replaced for the lookup", `alias claude='PATH=/opt/x claude'`, invocationUnknown},
		{"sudo is not read", `alias claude='sudo claude'`, invocationUnknown},
		{"case pattern is not a command", "claude () \n{ \n    case \"$1\" in \n        claude)\n            other\n        ;;\n    esac\n}", invocationUnknown},
		{"here-document body is not read", "claude () \n{ \n    cat <<EOF\nclaude\nEOF\n\n}", invocationUnknown},
		{"unclosed quote", `claude () { echo "claude; }`, invocationUnknown},

		{"never named", `alias claude='npx @anthropic-ai/claude-code'`, invocationNone},
		{"another name", `claude=myclaude`, invocationNone},
		{"fish alias that runs npx", "# Defined via `source`\nfunction claude --wraps='npx x' --description 'alias claude npx x'\n  npx x $argv\n        \nend", invocationNone},
		{"a variable", "claude () \n{ \n    \"$CLAUDE_BIN\" \"$@\"\n}", invocationNone},

		{"command and a flag", `alias claude='command claude --flag'`, invocationName},
		{"assignment prefix", `alias claude='FOO=1 claude'`, invocationName},
		{"bash function, command", "claude () \n{ \n    command claude \"$@\"\n}", invocationName},
		{"bash one-line function", `claude () { command claude "$@"; }`, invocationName},
		{"exec bare name", "claude () \n{ \n    exec claude \"$@\"\n}", invocationName},
		{"after a pipeline that does not hold it", "claude () \n{ \n    printf '%s\\n' \"$@\" | grep -q -- --resume && echo resuming;\n    command claude \"$@\"\n}", invocationName},
		{"zsh two lines, newline only", "claude () {\n\techo \"starting claude\"\n\tcommand claude \"$@\"\n}", invocationName},
		{"fish with comment and header", "# Defined in /h/.config/fish/config.fish @ line 3\nfunction claude --wraps=claude --description 'run claude'\n    # start claude\n    echo \"starting claude\"\n    command claude $argv\nend", invocationName},
		{"fish and", "# Defined in /h/c.fish @ line 1\nfunction claude\n    test -d ~/w; and command claude $argv\nend", invocationName},
		{"after cd and &&", `alias claude='cd ~/w && claude'`, invocationName},
		{"escaped to skip the alias", `alias claude='\claude --x'`, invocationName},
		{"quoted command word", "claude () \n{ \n    \"claude\" \"$@\"\n}", invocationName},
		{"env with an assignment", `alias claude='env FOO=1 claude'`, invocationName},
		{"zsh noglob", `claude='noglob claude'`, invocationName},
		{"if branch", "claude () \n{ \n    if [ -n \"$1\" ]; then\n        command claude \"$@\";\n    else\n        command claude;\n    fi\n}", invocationName},
		{"zsh case branch", "claude () {\n\tcase $1 in\n\t\t(--plain) command claude ;;\n\tesac\n}", invocationName},
		{"alias with an escaped quote", `alias claude='echo "it'\''s"; claude'`, invocationName},
		{"alias whose value leaves a quote open", `alias claude='echo it'\''s; claude'`, invocationUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			if got := definitionInvocation(tc.def, "claude"); got != tc.want {
				t.Fatalf("definitionInvocation(%q) = %d, want %d", tc.def, got, tc.want)
			}
		})
	}
}

func TestClassifyProviderOwnDefinitions(t *testing.T) {
	const shim = "/h/shims"
	fsys := fakeShimFS{
		exec:   map[string]bool{"/h/shims/claude": true, "/h/real/claude": true},
		marker: map[string]bool{"/h/shims/claude": true},
	}.fs()
	dirs := []string{"/h/shims", "/h/real"}
	cases := []struct {
		label, kind, def, status, token string
	}{
		{"reviewer alias", "alias", `alias claude='echo claude is disabled'`, providerUnclassified, ""},
		{"reviewer function", "function", "claude () \n{ \n    echo \"claude not installed\"\n}", providerUnclassified, ""},
		{"exec of an absolute path bypasses the shim", "function", "claude () \n{ \n    exec /h/real/claude \"$@\"\n}", providerAbsolute, "/h/real/claude"},
		{"function built from a variable", "function", "claude () \n{ \n    \"$CLAUDE_BIN\" \"$@\"\n}", providerAbsolute, `$CLAUDE_BIN`},
		{"command claude", "function", "claude () \n{ \n    command claude \"$@\"\n}", providerWrapped, ""},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			got := classifyProvider(providerFacts{Name: "claude", Kind: tc.kind, Definition: tc.def, First: "/h/shims/claude", Dirs: dirs}, shim, fsys)
			if got.Status != tc.status || !got.Own || got.Truncated {
				t.Fatalf("got %+v, want %s", got, tc.status)
			}
			if tc.token != "" && got.Token != tc.token {
				t.Fatalf("token %q, want %q", got.Token, tc.token)
			}
		})
	}
	msg := baseMessage("bash", "claude", providerState{Own: true, Status: providerUnclassified})
	if msg != "Your own claude command in bash names claude, but not as a command Festival recognises, so Festival cannot tell whether it starts under obey. To start it under obey: obey wrap claude." {
		t.Fatalf("message %q", msg)
	}
	if long := baseMessage("bash", "claude", providerState{Own: true, Status: providerUnclassified, Truncated: true}); long == msg {
		t.Fatalf("a long definition got the unrecognised-command message: %q", long)
	}
}
