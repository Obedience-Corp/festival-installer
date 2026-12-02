package app

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

const (
	providerReady        = "ready"
	providerWrapped      = "wrapped_custom"
	providerAbsolute     = "absolute_path"
	providerReordered    = "reordered"
	providerShadowed     = "shadowed"
	providerNotInstalled = "not_installed"
	providerUnavailable  = "shims_unavailable"
	providerUnclassified = "unclassified"

	undoKeepPathOrder = "festival setup integrations --keep-path-order"
	undoEnable        = "festival setup integrations --enable"
	undoDisable       = "festival setup integrations --disable"
)

type shimFS struct {
	Executable func(path string) bool
	HasMarker  func(path string) bool
	Resolve    func(path string) string
	Expand     func(path string) string
}

type providerState struct {
	Own      bool
	Status   string
	Resolved string
	Winner   string
	Token    string
}

type providerFacts struct {
	Name       string
	Kind       string
	Definition string
	Truncated  bool
	First      string
	Dirs       []string
}

// classifyProvider decides in a fixed order: nothing real to wrap, a definition
// that names an absolute provider path (it bypasses the shim even when the
// shim resolves first), the shell's own search landing on the shim, otherwise
// shadowed by the directory that does win.
func classifyProvider(p providerFacts, shimDir string, fsys shimFS) providerState {
	st := providerState{Resolved: p.First, Own: p.Kind == "function" || p.Kind == "alias"}
	real := realProviderPath(p, shimDir, fsys)
	if token := absoluteProviderToken(p.Definition, p.Name); token != "" && (real != "" || fsys.Executable(fsys.Expand(token))) {
		st.Status, st.Token = providerAbsolute, token
		return st
	}
	if real == "" {
		st.Status = providerNotInstalled
		return st
	}
	if p.First == "" || fsys.Resolve(filepath.Dir(p.First)) != fsys.Resolve(shimDir) {
		st.Status = providerShadowed
		if p.First != "" {
			st.Winner = filepath.Dir(p.First)
		}
		return st
	}
	if st.Own && p.Truncated {
		st.Status = providerUnclassified
		return st
	}
	if st.Own && !invokesName(p.Definition, p.Name) {
		st.Status, st.Token = providerAbsolute, otherCommand(p.Definition, p.Kind, p.Name)
		return st
	}
	st.Status = providerReady
	if st.Own {
		st.Status = providerWrapped
	}
	return st
}

func realProviderPath(p providerFacts, shimDir string, fsys shimFS) string {
	shim := fsys.Resolve(shimDir)
	for _, dir := range p.Dirs {
		if !filepath.IsAbs(dir) || fsys.Resolve(dir) == shim {
			continue
		}
		candidate := filepath.Join(dir, p.Name)
		if fsys.Executable(candidate) && !fsys.HasMarker(candidate) {
			return candidate
		}
	}
	return ""
}

func absoluteProviderToken(definition, name string) string {
	re := regexp.MustCompile(`(^|[\s='"(;&|])((?:/|~/|\$HOME/|\$\{HOME\}/)[^\s'"();&|]*/` + regexp.QuoteMeta(name) + `)($|[\s'");&|])`)
	if m := re.FindStringSubmatch(definition); m != nil {
		return m[2]
	}
	return ""
}

// definitionBody drops the parts of a printed definition that name the
// definition itself (a function header, `alias name=`, fish's --wraps and
// --description options), leaving what it runs.
func definitionBody(definition, name string) string {
	q := regexp.QuoteMeta(name)
	body := regexp.MustCompile(`^.*?\bfunction\s+`+q+`\b`).ReplaceAllString(definition, "")
	body = regexp.MustCompile(`\s--?[A-Za-z][\w-]*(=('[^']*'|"[^"]*"|\S+))?(\s+('[^']*'|"[^"]*"))?`).ReplaceAllString(" "+body, " ")
	body = regexp.MustCompile(`^\s*(function\s+)?`+q+`\s*\(\)`).ReplaceAllString(body, "")
	return regexp.MustCompile(`^\s*(alias\s+)?`+q+`=`).ReplaceAllString(body, "")
}

// invokesName reports whether the person's definition runs the bare name, so
// the shell's PATH search, and with it the shim, is what finally runs.
func invokesName(definition, name string) bool {
	re := regexp.MustCompile(`(^|[\s;&|({'"])((command|builtin|exec)\s+)?` + regexp.QuoteMeta(name) + `($|[\s;&|)'"])`)
	return re.MatchString(definitionBody(definition, name))
}

// otherCommand names the first command word of a definition that does not
// run the bare name, for the message; it is never run.
func otherCommand(definition, _, name string) string {
	for _, field := range strings.Fields(definitionBody(definition, name)) {
		word := strings.Trim(field, `'"{};`)
		if word != "" {
			return word
		}
	}
	return "another command"
}

func namesAbsoluteProvider(definition, name string) bool {
	return absoluteProviderToken(definition, name) != ""
}

func osShimFS() shimFS {
	return shimFS{
		Executable: func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
		},
		HasMarker: hasShimMarker,
		Resolve:   resolvePath,
		Expand:    expandHome,
	}
}

// hasShimMarker recognises a shim only by its first two lines, as obey writes them.
func hasShimMarker(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	head, _ := io.ReadAll(io.LimitReader(f, 512))
	lines := strings.SplitN(string(head), "\n", 3)
	return len(lines) >= 2 && strings.HasPrefix(lines[0], "#!") && strings.HasPrefix(lines[1], shimMarkerPrefix)
}

func shadowCandidates(dir, home string) []string {
	out := []string{dir}
	if home != "" && strings.HasPrefix(dir, home+"/") {
		rel := strings.TrimPrefix(dir, home)
		out = append(out, "$HOME"+rel, "${HOME}"+rel, "~"+rel)
	}
	return out
}

// findShadowLine returns the 1-based number of the first non-comment line at or
// after byte offset from that names dir. It never returns the line's text,
// which can hold a token.
func findShadowLine(text string, from int, dir, home string) int {
	if dir == "" {
		return 0
	}
	candidates := shadowCandidates(dir, home)
	offset := 0
	for i, line := range strings.SplitAfter(text, "\n") {
		start := offset
		offset += len(line)
		if start < from {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		for _, c := range candidates {
			if strings.Contains(trimmed, c) {
				return i + 1
			}
		}
	}
	return 0
}

type shimProbeContext struct {
	shell      string
	target     integrationShellTarget
	home       string
	check      bool
	shimDir    string
	helpers    []string
	profiles   []string
	state      *shimState
	unwritable []string
}

func (sc shimProbeContext) writableProfiles() []string {
	if sc.state.KeepPathOrder || sc.state.blocked != "" {
		return nil
	}
	var out []string
	for _, p := range sc.profiles {
		if !slices.Contains(sc.state.Declined, p) {
			out = append(out, p)
		}
	}
	return out
}

func (sc *shimProbeContext) decline(path string) {
	sc.state.Written = removeString(sc.state.Written, path)
	sc.state.Declined = addUnique(sc.state.Declined, path)
}

func (sc *shimProbeContext) skip(path, why string) {
	sc.unwritable = append(sc.unwritable, path+" ("+why+")")
}

const probeTimeoutMessage = "The shell did not finish starting in the time Festival allows its provider check (15 seconds in all for a repair, about 5 seconds for a check), so Festival could not check which command a typed claude, codex or grok runs. Nothing here is known to be broken; the next repair checks it again."

// probeModes lists the shell starts the provider probe runs, the one the
// platform's terminals use first. Bash reads .bashrc alone in a non-login
// start (Linux terminals), while a login file that sources .bashrc re-runs the
// helper after it (macOS terminals start login shells), so each start can see
// a shadow the other cannot. The non-login start is also the cheaper one.
func probeModes(goos, shell string) []string {
	switch {
	case shell == "bash" && goos == "darwin":
		return []string{"-lic", "-ic"}
	case shell == "bash":
		return []string{"-ic", "-lic"}
	}
	return []string{"-lic"}
}

type probeOutcome int

const (
	probeDone probeOutcome = iota
	probeTimedOut
	probeFailed
)

// beforeProbeStart is a test seam called before each probe shell start.
var beforeProbeStart = func(string) {}

// probeProviders runs the starts in order and merges them. When a later start
// runs out of time after an earlier one completed, what the completed start
// showed is returned as partial.
func (r *IntegrationReport) probeProviders(ctx context.Context, sc shimProbeContext) (map[string]providerState, bool, probeOutcome) {
	var merged map[string]providerState
	modes := orderedModes(probeModes(runtime.GOOS, sc.shell), sc.state.UncheckedStart)
	for i, mode := range modes {
		states, outcome := probeProvidersOnce(ctx, sc, mode)
		switch {
		case outcome == probeTimedOut && merged != nil:
			sc.state.UncheckedStart = mode
			return merged, true, probeDone
		case outcome != probeDone:
			return nil, false, outcome
		}
		merged = mergeProbeStates(merged, states)
		if i == len(modes)-1 && len(modes) > 1 {
			sc.state.UncheckedStart = ""
		}
	}
	return merged, false, probeDone
}

// orderedModes puts the start a previous run could not finish first, so a
// slow login or non-login start is not left unchecked run after run.
func orderedModes(modes []string, unchecked string) []string {
	if unchecked == "" || len(modes) < 2 || modes[0] == unchecked || !slices.Contains(modes, unchecked) {
		return modes
	}
	out := []string{unchecked}
	for _, m := range modes {
		if m != unchecked {
			out = append(out, m)
		}
	}
	return out
}

// partialNote says which kind of terminal a partial bash result covers.
func partialNote(unchecked string) string {
	if unchecked == "-lic" {
		return " (checked in non-login terminals only)"
	}
	return " (checked in login terminals only)"
}

// mergeProbeStates keeps, per provider, the worse of the two starts' results
// (absolute_path, shadowed, wrapped_custom, ready, not_installed, worst first):
// a person typing in either kind of terminal gets that one. own_definition is
// true when either start saw the person's definition.
func mergeProbeStates(merged, next map[string]providerState) map[string]providerState {
	if merged == nil {
		return next
	}
	for name, st := range next {
		was := merged[name]
		own := was.Own || st.Own
		if probeRank[st.Status] > probeRank[was.Status] {
			was = st
		}
		was.Own = own
		merged[name] = was
	}
	return merged
}

func probeProvidersOnce(ctx context.Context, sc shimProbeContext, mode string) (map[string]providerState, probeOutcome) {
	nonce, err := shellsetup.NewProbeNonce()
	if err != nil {
		return nil, probeFailed
	}
	if ctx.Err() != nil {
		return nil, probeTimedOut
	}
	beforeProbeStart(mode)
	script := shellsetup.ProbeShims(sc.shell, sc.helpers, providerNames, nonce)
	out, err := shellsetup.RunProbe(ctx, sc.target.Path, mode, script)
	if err != nil && endedByTime(ctx, err) {
		return nil, probeTimedOut
	}
	parsed := shellsetup.ParseProbe(out, nonce)
	if err != nil || !parsed.Ready {
		return nil, probeFailed
	}
	states := map[string]providerState{}
	fsys := osShimFS()
	for _, name := range providerNames {
		p := parsed.Providers[name]
		states[name] = classifyProvider(providerFacts{Name: name, Kind: p.Kind, Definition: p.Definition, Truncated: p.Truncated, First: p.First, Dirs: parsed.SearchDirs}, sc.shimDir, fsys)
	}
	return states, probeDone
}

// writeShimBlocks appends or moves the shim block in each profile. A damaged
// block is a decline and a read-only or unwritable profile is skipped; neither
// fails the repair. Only cancellation stops it.
func (r *IntegrationReport) writeShimBlocks(ctx context.Context, sc *shimProbeContext, targets []string) ([]string, error) {
	var written []string
	block := shellsetup.ShimBlock(sc.shell, sc.shimDir)
	for _, path := range targets {
		f, err := shellsetup.Read(path)
		if err != nil {
			sc.skip(path, err.Error())
			continue
		}
		next, err := shellsetup.EnsureShimAtEnd(string(f.Data), isFishProfile(path), block)
		if err != nil {
			sc.decline(path)
			continue
		}
		if next != string(f.Data) {
			if f.Exists && f.Mode.Perm()&0o200 == 0 {
				sc.skip(path, "it is read-only")
				continue
			}
			if _, err := f.Write(ctx, []byte(next), filepath.Join(sc.home, "backups", "integration")); err != nil {
				if ctx.Err() != nil {
					return written, ctx.Err()
				}
				sc.skip(path, err.Error())
				continue
			}
			written = append(written, path)
			r.Changed = true
		}
		sc.state.Written = addUnique(sc.state.Written, path)
	}
	return written, nil
}

// blocksNeedWriting is the read-only twin of writeShimBlocks used by --check.
func (r *IntegrationReport) blocksNeedWriting(sc *shimProbeContext, targets []string) bool {
	block := shellsetup.ShimBlock(sc.shell, sc.shimDir)
	for _, path := range targets {
		f, err := shellsetup.Read(path)
		if err != nil {
			continue
		}
		next, err := shellsetup.EnsureShimAtEnd(string(f.Data), isFishProfile(path), block)
		if err != nil || next == string(f.Data) {
			continue
		}
		if f.Exists && f.Mode.Perm()&0o200 == 0 {
			sc.skip(path, "it is read-only")
			continue
		}
		return true
	}
	return false
}

func collectShadowEvidence(before map[string]providerState, targets []string) map[string]shadowEvidence {
	home, _ := os.UserHomeDir()
	found := map[string]shadowEvidence{}
	for _, path := range targets {
		f, err := shellsetup.Read(path)
		if err != nil || !f.Exists {
			continue
		}
		text := string(f.Data)
		_, from, _ := shellsetup.MarkedSpan(text, shellsetup.Begin, shellsetup.End)
		if from < 0 {
			from = 0
		}
		for _, name := range providerNames {
			st := before[name]
			if st.Status != providerShadowed {
				continue
			}
			if _, done := found[name]; done {
				continue
			}
			if line := findShadowLine(text, from, st.Winner, home); line > 0 {
				found[name] = shadowEvidence{File: path, Line: line, Dir: st.Winner}
			}
		}
	}
	return found
}

// reconcileProviders probes once, writes or moves the shim block when a
// provider resolves ahead of the shim, probes again after a write, and adds
// one provider_wrapper check per provider.
// reconcileProviders runs inside the shim phase: phase bounds every probe start
// together; ctx is the run's own context and is used for the writes, so a
// block decided from a completed probe is written even when the phase ends.
func (r *IntegrationReport) reconcileProviders(ctx, phase context.Context, sc shimProbeContext) bool {
	if sc.state.KeepPathOrder {
		r.removeShimBlocks(ctx, sc.state, sc.profiles, sc.home, sc.check)
	} else {
		r.recordDeclines(sc)
	}
	before, partial, outcome := r.probeProviders(phase, sc)
	unverifiedMove := false
	if outcome != probeDone {
		r.providersNotChecked(sc, outcome)
		return false
	}
	after := before
	var written []string
	evidence := map[string]shadowEvidence{}
	wouldFix := false
	if shadowedCount(before) > 0 {
		if sc.state.blocked != "" {
			for _, path := range sc.profiles {
				sc.skip(path, "Festival's record of its provider PATH line could not be read")
			}
		}
		targets := sc.writableProfiles()
		switch {
		case sc.check:
			wouldFix = r.blocksNeedWriting(&sc, targets)
		case len(targets) > 0:
			evidence = collectShadowEvidence(before, targets)
			var err error
			if written, err = r.writeShimBlocks(ctx, &sc, targets); err != nil {
				r.add("profile", "failed", err.Error(), "", true)
				return false
			}
			if len(written) > 0 {
				verified, morePartial, outcome := r.probeProviders(phase, sc)
				if outcome == probeDone {
					after, partial = verified, morePartial
				} else {
					after, partial, unverifiedMove = assumeMoved(before), true, true
				}
			}
		}
	}
	rep := providerReport{Shell: sc.shell, ShellPath: sc.target.Path, Written: written, Evidence: evidence, WouldFix: wouldFix, Unwritable: sc.unwritable, KeepOrder: sc.state.KeepPathOrder}
	if len(sc.profiles) > 0 {
		rep.Profile = sc.profiles[0]
	}
	if w := sc.writableProfiles(); len(w) > 0 {
		rep.Profile = w[0]
	}
	if !sc.state.KeepPathOrder {
		rep.Declined = firstDeclined(sc)
	}
	for _, c := range providerChecksFor(rep, before, after) {
		if partial {
			c.TimedOut = true
			note := partialNote(sc.state.UncheckedStart)
			if unverifiedMove {
				note = " (Festival moved its line but ran out of time before checking the result)"
			}
			c.Message = strings.TrimSuffix(c.Message, ".") + note + "."
		}
		r.addProvider(c, c.Status == providerShadowed && c.Repairable)
	}
	return true
}

// assumeMoved stands for a re-probe that ran out of time after the block was
// written: the providers it was written for are reported reordered, tagged
// timed_out because that was not verified.
func assumeMoved(before map[string]providerState) map[string]providerState {
	after := map[string]providerState{}
	for name, st := range before {
		if st.Status == providerShadowed {
			st.Status, st.Winner = providerReady, ""
		}
		after[name] = st
	}
	return after
}

// providersNotChecked reports a probe that learned nothing: fresh_shell, and
// one provider_wrapper check per provider, all timed out when time ran out.
func (r *IntegrationReport) providersNotChecked(sc shimProbeContext, outcome probeOutcome) {
	if outcome != probeTimedOut {
		r.add("fresh_shell", "failed", "The shell did not load the expected helpers. Check terminal startup errors, then repair setup.", sc.target.Path, true)
		return
	}
	r.addTimedOut("fresh_shell", sc.target.Path, probeTimeoutMessage)
	for _, name := range providerNames {
		r.addTimedOut("provider_wrapper", sc.target.Path, "Festival did not finish checking which command a typed "+name+" runs. Nothing here is known to be broken; the next repair checks it again.")
		r.Checks[len(r.Checks)-1].Provider = name
	}
}

func shadowedCount(states map[string]providerState) int {
	n := 0
	for _, st := range states {
		if st.Status == providerShadowed {
			n++
		}
	}
	return n
}

func firstDeclined(sc shimProbeContext) string {
	for _, path := range sc.profiles {
		if slices.Contains(sc.state.Declined, path) {
			return path
		}
	}
	return ""
}

// recordDeclines turns a profile the installer wrote a shim block into, and
// whose block is now gone or damaged, into a decline. Only the person's edit
// removes a block the installer recorded: every removal by the installer also
// clears the profile from Written.
func (r *IntegrationReport) recordDeclines(sc shimProbeContext) {
	for _, path := range sc.profiles {
		if !slices.Contains(sc.state.Written, path) {
			continue
		}
		f, err := shellsetup.Read(path)
		if err != nil {
			continue
		}
		present, _, err := shellsetup.ShimAtEnd(string(f.Data), isFishProfile(path))
		if err == nil && present {
			continue
		}
		sc.decline(path)
	}
	for _, path := range sc.profiles {
		f, err := shellsetup.Read(path)
		if err != nil || slices.Contains(sc.state.Written, path) || slices.Contains(sc.state.Declined, path) {
			continue
		}
		if present, _, err := shellsetup.ShimAtEnd(string(f.Data), isFishProfile(path)); err == nil && present {
			sc.state.Written = addUnique(sc.state.Written, path)
		}
	}
}

func expandHome(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	for _, prefix := range []string{"~/", "$HOME/", "${HOME}/"} {
		if rest, ok := strings.CutPrefix(path, prefix); ok {
			return filepath.Join(home, rest)
		}
	}
	return path
}

var probeRank = map[string]int{providerNotInstalled: 0, providerReady: 1, providerWrapped: 2, providerUnclassified: 3, providerShadowed: 4, providerAbsolute: 5}

// isFishProfile tells a fish startup file, which has no here-documents.
func isFishProfile(path string) bool { return filepath.Base(path) == "config.fish" }
