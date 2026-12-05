package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
	"github.com/Obedience-Corp/festival-installer/internal/state"
	"github.com/Obedience-Corp/festival-installer/internal/state/lock"
)

const IntegrationSchema = "festival-integrations/v1"

type IntegrationCheck struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	Message       string `json:"message"`
	Path          string `json:"path,omitempty"`
	Repairable    bool   `json:"repairable"`
	Provider      string `json:"provider,omitempty"`
	Resolved      string `json:"resolved,omitempty"`
	Shadow        string `json:"shadow,omitempty"`
	Undo          string `json:"undo,omitempty"`
	TimedOut      bool   `json:"timed_out,omitempty"`
	Cause         string `json:"cause,omitempty"`
	OwnDefinition bool   `json:"own_definition,omitempty"`
}

type IntegrationReport struct {
	Schema         string             `json:"schema"`
	Capabilities   []string           `json:"capabilities,omitempty"`
	Shell          string             `json:"shell"`
	Ready          bool               `json:"ready"`
	Changed        bool               `json:"changed"`
	NewTerminal    bool               `json:"new_terminal"`
	Disabled       bool               `json:"disabled"`
	Checks         []IntegrationCheck `json:"checks"`
	NewlyWrapped   []string           `json:"newly_wrapped,omitempty"`
	NewlyReordered []string           `json:"newly_reordered,omitempty"`
	ReorderOnly    bool               `json:"reorder_only,omitempty"`
	// CodexHooksChanged is set by the run whose bridge install rewrote Codex's
	// hook entries; Codex asks the person to review them at its next start.
	CodexHooksChanged bool `json:"codex_hooks_changed,omitempty"`
	// CodexHooksPending stays set until the app has shown the Codex notice.
	CodexHooksPending bool `json:"codex_hooks_pending,omitempty"`
	runCtx            context.Context
	shimLineMoved     bool
	// reorderUnrecorded is set when a line was written that the shim state
	// could not hold as pending, so the installer cannot promise a notice.
	reorderUnrecorded bool
	// movedFiles is every startup file this run wrote.
	movedFiles       []string
	verifiedProfiles []shellProfiles
}

// shellProfiles is one shell's startup files and whether this report verified
// every provider for that shell.
type shellProfiles struct {
	Profiles []string
	Verified bool
}

type IntegrationOptions struct {
	Shell         string
	Check         bool
	Disable       bool
	Enable        bool
	KeepPathOrder bool
}

type integrationSettings struct {
	Disabled bool     `json:"disabled"`
	Files    []string `json:"files,omitempty"`
	Helpers  []string `json:"helpers,omitempty"`
	shim     shimState
}

// checkBudget bounds a whole --check run, which the app gives 10 seconds.
const checkBudget = 6 * time.Second

// shimStateWriteBudget bounds the write that records a moved startup file. It
// outlives the run's cancellation: the line is already in the person's file.
const shimStateWriteBudget = 5 * time.Second

var integrationMu sync.Mutex

// ReconcileIntegrations is shared by the desktop sidecar and CLI lifecycle.
// Inspection never creates state. Apply takes both an in-process mutex and the
// existing installer lock so concurrent app/CLI repair cannot duplicate blocks.
func ReconcileIntegrations(ctx context.Context, opts IntegrationOptions) (IntegrationReport, error) {
	return reconcileIntegrations(ctx, opts, os.Geteuid())
}

func reconcileIntegrations(ctx context.Context, opts IntegrationOptions, euid int) (IntegrationReport, error) {
	r := IntegrationReport{Schema: IntegrationSchema, Capabilities: []string{"linux_terminal_input_setup"}, Ready: true, Checks: []IntegrationCheck{}}
	if err := ctx.Err(); err != nil {
		return r, err
	}
	if opts.Check && (opts.Enable || opts.Disable || opts.KeepPathOrder) || opts.Enable && opts.Disable || opts.KeepPathOrder && (opts.Enable || opts.Disable) {
		return r, fmt.Errorf("check, enable, disable and keep-path-order options conflict")
	}
	// Never run user startup files or provider hook installers as root, including
	// health checks. sudo -E may retain a user's HOME and otherwise change ownership.
	if euid == 0 {
		r.add("user", "failed", "Terminal integration must run as your normal user, without sudo. Run festival setup integrations as yourself.", "", true)
		return r, nil
	}
	parent := ctx
	if opts.Check {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, checkBudget)
		defer cancel()
	}
	r.runCtx = ctx
	targets, shellErr := integrationShells(ctx, opts.Shell)
	r.Shell = "unknown"
	if len(targets) > 0 {
		r.Shell = targets[0].Name
	}
	home, err := state.Home(ctx)
	if err != nil {
		return r, err
	}
	if !opts.Check {
		integrationMu.Lock()
		defer integrationMu.Unlock()
		l, err := lock.NewFileLock(home)
		if err != nil {
			return r, err
		}
		release, err := l.Acquire(ctx, 15*time.Second)
		if err != nil {
			return r, err
		}
		defer func() { _ = release() }()
	}
	settingsFile, err := shellsetup.Read(filepath.Join(home, "integrations.json"))
	if err != nil {
		return r, err
	}
	var settings integrationSettings
	if settingsFile.Exists {
		if err := json.Unmarshal(settingsFile.Data, &settings); err != nil {
			return r, fmt.Errorf("read integration preferences: %w", err)
		}
	}
	shimPath := filepath.Join(home, shimStateName)
	shimFile, shim, err := readShimState(shimPath)
	if err != nil {
		shim = shimState{blocked: err.Error()}
		r.addProvider(IntegrationCheck{ID: "shim_state", Status: "unreadable", Message: "Festival's record of its provider PATH line could not be read (" + err.Error() + "), so it will not add or move that line and will not overwrite the record. Fix or remove " + shimPath + ", then repair setup.", Path: shimPath}, false)
	}
	settings.shim = shim
	if opts.Enable {
		settings.shim.Declined, settings.shim.KeepPathOrder = nil, false
	}
	if opts.KeepPathOrder {
		if settings.shim.blocked != "" {
			return r, fmt.Errorf("cannot record --keep-path-order: %s", settings.shim.blocked)
		}
		settings.shim.KeepPathOrder = true
	}
	if opts.Enable {
		settings.Disabled = false
	}
	if opts.Disable {
		settings.Disabled = true
	}
	if settings.Disabled {
		r.Disabled, r.Ready = true, false
		for _, target := range targets {
			if target.Unavailable != nil {
				if !opts.Disable {
					r.add("shell", "unavailable", target.Unavailable.Error(), target.Path, true)
				}
				continue
			}
			if !shellsetup.Supported(target.Name) {
				continue
			}
			profiles, err := integrationProfilesFor(ctx, target)
			if err != nil {
				r.add("profile", "failed", err.Error(), target.Path, true)
			}
			for _, path := range profiles {
				settings.Files = addUnique(settings.Files, path)
			}
		}
		for _, path := range settings.Files {
			r.profile(ctx, path, "", home, opts.Check)
		}
		r.removeShimBlocks(ctx, &settings.shim, settings.Files, home, opts.Check)
		r.removeShimDir(ctx, home, obeyPathForShimRemoval(ctx), opts.Check)
		if shellErr != nil && !opts.Disable {
			r.add("shell", "unavailable", shellErr.Error(), "", true)
		}
		r.Checks = append(r.Checks, IntegrationCheck{ID: "preference", Status: "disabled", Message: "Automatic terminal integration is disabled. Enable it in setup to use ordinary provider commands.", Repairable: true})
	} else if shellErr != nil {
		r.add("shell", "unavailable", shellErr.Error(), "", true)
	} else {
		reconcileShellTargets(ctx, &r, &settings, home, opts.Check, targets)
	}
	shellChanged := r.Changed || r.shimLineMoved
	// Provider hooks remain useful for observation and explicit wrapped launches
	// even when startup integration is disabled.
	if ctx.Err() == nil {
		reconcileBridge(ctx, &r, opts.Check)
	}
	if !settings.Disabled && ctx.Err() == nil {
		reconcileTerminalInput(ctx, &r, opts.Check)
	}
	r.fillNotRun(ctx, targets, !settings.Disabled && shellErr == nil)
	if !opts.Check {
		var changed bool
		data, err := json.MarshalIndent(settings, "", "  ")
		if err == nil {
			changed, err = writeIntegrationSettings(ctx, settingsFile, append(data, '\n'), filepath.Join(home, "backups", "integration"))
		}
		// The shim state is written on every exit after a line was written, so
		// a repair that fails late still leaves the moved file pending.
		if settings.shim.blocked == "" {
			settings.shim.dropStalePending()
		}
		if r.CodexHooksChanged && settings.shim.blocked == "" {
			settings.shim.CodexHooksPending = true
		}
		shimCtx, stopShim := context.WithTimeout(context.WithoutCancel(ctx), shimStateWriteBudget)
		shimErr := writeProviderShimState(shimCtx, shimFile, settings.shim, home)
		stopShim()
		if err != nil {
			r.foldShimLineMove(false)
			return r, err
		}
		r.Changed = r.Changed || changed
		if shimErr != nil {
			r.foldShimLineMove(false)
			return r, shimErr
		}
	}
	r.CodexHooksPending = settings.shim.blocked == "" && settings.shim.CodexHooksPending
	r.NewTerminal = shellChanged && !r.Disabled
	r.foldShimLineMove(true)
	r.attachWrapNotice(home, settings.Disabled)
	return r, parent.Err()
}

func (r *IntegrationReport) foldShimLineMove(finished bool) {
	r.ReorderOnly = finished && r.shimLineMoved && !r.Changed && !r.reorderUnrecorded
	r.Changed = r.Changed || r.shimLineMoved
}

var (
	writeIntegrationSettings = func(ctx context.Context, f shellsetup.File, data []byte, backupDir string) (bool, error) {
		return f.Write(ctx, data, backupDir)
	}
	writeProviderShimState = writeShimState
)

// integrationAfterInstall retains a partial report when binary placement
// succeeded but user configuration could not be completed.
func integrationAfterInstall(ctx context.Context, disabled bool) *IntegrationReport {
	r, err := ReconcileIntegrations(ctx, IntegrationOptions{Disable: disabled})
	if err != nil {
		r.add("setup", "failed", err.Error(), "", true)
	}
	return &r
}

func IntegrationNote(r *IntegrationReport) string {
	if r == nil {
		return ""
	}
	if r.Disabled {
		return "Automatic terminal setup is disabled. Enable it with festival setup integrations --enable."
	}
	if r.Ready {
		if r.NewTerminal {
			return "Terminal integration is configured. Open a new terminal to use it."
		}
		return "Terminal integration is ready."
	}
	var problems []string
	for _, c := range r.Checks {
		if c.Status != "ready" && c.Status != "not_required" {
			problems = append(problems, c.Message)
		}
	}
	return "Components are installed, but setup needs attention: " + strings.Join(problems, " ") + " Retry with festival setup integrations."
}

func (r *IntegrationReport) add(id, status, message, path string, repairable bool) {
	if r.runCtx != nil && r.runCtx.Err() != nil && status != "ready" && status != "not_required" && status != "disabled" {
		r.addTimedOut(id, path, timedOutMessage)
		return
	}
	r.Checks = append(r.Checks, IntegrationCheck{ID: id, Status: status, Message: message, Path: path, Repairable: repairable})
	if status != "ready" && status != "not_required" {
		r.Ready = false
	}
}

func addUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func reconcileShellTargets(ctx context.Context, r *IntegrationReport, settings *integrationSettings, home string, check bool, targets []integrationShellTarget) {
	for _, target := range targets {
		if target.Unavailable != nil {
			r.add("shell", "unavailable", target.Unavailable.Error(), target.Path, true)
			continue
		}
		if !shellsetup.Supported(target.Name) {
			r.add("shell", "unsupported", "Automatic integration supports Bash, Zsh, Fish and PowerShell. Choose one with --shell, or disable automatic terminal integration in advanced setup.", target.Path, false)
			continue
		}
		reconcileShell(ctx, r, settings, home, check, target)
	}
}

func reconcileShell(ctx context.Context, r *IntegrationReport, settings *integrationSettings, home string, check bool, target integrationShellTarget) {
	checksAt := len(r.Checks)
	shell := target.Name
	origin, _ := DetectSuite(ctx)
	var paths, snippets, helpers []string
	wrap := providerWrapEligible(runtime.GOOS, shell)
	var shim shimPlan
	obeyGone := false
	phase := ctx
	for _, tool := range []string{"camp", "fest", "obey"} {
		path, _, err := resolveToolFrom(ctx, tool, origin)
		if err != nil && endedByTime(ctx, err) {
			r.addTimedOut(tool, "", timedOutMessage)
			return
		}
		if err != nil && tool == "obey" {
			r.add("wrapper", "not_required", "Install Obey to enable provider control.", "", false)
			wrap, obeyGone = false, true
			continue
		}
		if err != nil {
			r.add(tool, "not_required", tool+" is not installed.", "", false)
			continue
		}
		if tool == "camp" {
			helpers = append(helpers, "cgo")
		}
		if tool == "fest" {
			helpers = append(helpers, "fgo")
		}
		paths = append(paths, path)
		if tool == "obey" && !wrap {
			r.add("wrapper", "not_required", "PTY provider wrapping is supported in Bash, Zsh and Fish on Linux and macOS.", path, false)
			continue
		}
		if tool == "obey" {
			var cancelPhase context.CancelFunc
			phase, cancelPhase = newShimPhase(ctx, check)
			defer cancelPhase()
			plan, ok := r.planShims(phase, home, path, check)
			if !ok {
				return
			}
			shim = plan
			if shim.Active {
				continue
			}
		}
		// pwsh selects an executable/profile, while both editions use the
		// PowerShell dialect expected by camp/fest's generators.
		dialect := shell
		if dialect == "pwsh" {
			dialect = "powershell"
		}
		args := []string{"shell-init", dialect}
		if tool == "obey" {
			args = []string{"wrap", "shell-init", shell}
		}
		out, err := shellsetup.Run(ctx, path, args...)
		if err != nil && endedByTime(ctx, err) {
			r.addTimedOut(tool, path, timedOutMessage)
			return
		}
		if err != nil || strings.TrimSpace(out) == "" {
			r.add(tool, "upgrade_required", fmt.Sprintf("Update or repair %s: shell integration could not be generated (%v).", tool, err), path, true)
			r.Checks[len(r.Checks)-1].Cause = causeShellInit
			return
		}
		snippets = append(snippets, out)
	}
	dropShims := providerWrapEligible(runtime.GOOS, shell) && (obeyGone || shim.Unavailable != "")
	if len(snippets) == 0 && !shim.Active {
		if dropShims {
			r.removeShimBlocks(ctx, &settings.shim, settings.Files, home, check)
			r.removeShimDir(ctx, home, "", check)
		}
		for _, profile := range settings.Files {
			r.profile(ctx, profile, "", home, check)
		}
		return
	}
	helper := filepath.Join(home, "shell", "festival."+shell)
	if shell == "pwsh" || shell == "powershell" {
		helper += ".ps1"
	}
	content := shellsetup.HeaderWithShims(shell, paths, shim.activeDir()) + strings.Join(snippets, "\n")
	file, err := shellsetup.Read(helper)
	if err != nil {
		r.add("helper", "failed", err.Error(), helper, true)
		return
	}
	if string(file.Data) != content {
		switch {
		case check && shim.Unknown:
			r.addTimedOut("helper", helper, timedOutMessage)
		case check:
			r.add("helper", "stale", "Terminal helpers need configuration or an update.", helper, true)
		default:
			changed, err := file.Write(ctx, []byte(content), "")
			if err != nil {
				r.add("helper", "failed", err.Error(), helper, true)
				return
			}
			r.Changed = r.Changed || changed
			r.add("helper", "ready", "Terminal helpers are configured.", helper, false)
		}
	} else {
		r.add("helper", "ready", "Terminal helpers are current.", helper, false)
	}
	settings.Helpers = addUnique(settings.Helpers, helper)
	profiles, err := integrationProfilesFor(ctx, target)
	if err != nil && endedByTime(ctx, err) {
		r.addTimedOut("profile", target.Path, "The shell did not report its startup files in time, so Festival could not check them. Nothing here is known to be broken; the next repair checks it again.")
		return
	}
	if err != nil {
		r.add("profile", "failed", err.Error(), "", true)
		return
	}
	for _, profile := range profiles {
		settings.Files = addUnique(settings.Files, profile)
		r.profile(ctx, profile, shellsetup.Block(shellsetup.Source(shell, helper)), home, check)
	}
	if dropShims {
		r.removeShimBlocks(ctx, &settings.shim, profiles, home, check)
		r.removeShimDir(ctx, home, "", check)
	}
	for _, c := range r.Checks[checksAt:] {
		if c.Cause == causeShimsUnsupported || c.TimedOut || c.ID == "shims" && c.Status == "removed" || c.ID == "profile" && c.Status == "unmatched" {
			continue
		}
		if c.Status != "ready" && c.Status != "not_required" {
			return
		}
	}
	if shim.Active && (shell == "bash" || shell == "zsh" || shell == "fish") {
		sc := shimProbeContext{shell: shell, target: target, home: home, check: check, shimDir: shim.Dir, helpers: helpers, profiles: profiles, state: &settings.shim}
		if !r.reconcileProviders(ctx, phase, sc) {
			return
		}
		r.add("fresh_shell", "ready", "New terminals load camp, fest and available provider helpers.", target.Path, false)
		return
	}
	probeWrap := wrap && !shim.Active
	args := []string{"-lic", shellsetup.ProbeHelpers(shell, helpers, probeWrap)}
	if shell == "pwsh" || shell == "powershell" {
		args = []string{"-NoLogo", "-NoExit"}
	}
	var out string
	if shell == "pwsh" || shell == "powershell" {
		out, err = shellsetup.RunProbeInput(ctx, target.Path, shellsetup.ProbeHelpers(shell, helpers, false)+"exit\n", args...)
	} else {
		out, err = shellsetup.RunProbe(ctx, target.Path, args...)
	}
	if err != nil && endedByTime(ctx, err) {
		r.addTimedOut("fresh_shell", target.Path, probeTimeoutMessage)
		return
	}
	if err != nil || !strings.Contains(out, "FESTIVAL_INTEGRATION_READY") {
		r.add("fresh_shell", "failed", "The shell did not load the expected helpers. Check terminal startup errors, then repair setup.", target.Path, true)
		return
	}
	if probeWrap {
		r.providerShimsUnavailable(shell, target.Path, shim.Unavailable, shim.Cause, shellsetup.ProviderConflicts(out))
	}
	r.add("fresh_shell", "ready", "New terminals load camp, fest and available provider helpers.", target.Path, false)
}

func (r *IntegrationReport) profile(ctx context.Context, path, block, home string, check bool) {
	f, err := shellsetup.Read(path)
	if err != nil {
		r.add("profile", "failed", err.Error(), path, true)
		return
	}
	content, err := shellsetup.Merge(string(f.Data), block)
	if err != nil {
		r.add("profile", "failed", err.Error(), path, false)
		return
	}
	if content == string(f.Data) {
		r.add("profile", "ready", "Terminal startup is configured.", path, false)
		return
	}
	if check {
		r.add("profile", "stale", "Terminal startup needs configuration.", path, true)
		return
	}
	changed, err := f.Write(ctx, []byte(content), filepath.Join(home, "backups", "integration"))
	if err != nil {
		r.add("profile", "failed", err.Error(), path, true)
		return
	}
	r.Changed = r.Changed || changed
	r.add("profile", "ready", "Terminal startup is configured. Open a new terminal to use it.", path, false)
}

// A GUI launch may not inherit ZDOTDIR exported by a terminal. Ask Zsh after
// its own .zshenv has run, without loading interactive profiles.
func integrationProfilesFor(ctx context.Context, target integrationShellTarget) ([]string, error) {
	shell := target.Name
	if shell == "pwsh" || shell == "powershell" {
		out, err := shellsetup.Run(ctx, target.Path, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", "[Console]::Write($PROFILE.CurrentUserAllHosts)")
		if err != nil {
			return nil, err
		}
		path := strings.TrimSpace(out)
		if !filepath.IsAbs(path) || strings.ContainsAny(path, "\r\n") {
			return nil, fmt.Errorf("%s did not report an absolute profile path", target.Path)
		}
		return []string{path}, nil
	}
	if shell == "zsh" {
		out, err := shellsetup.Run(ctx, target.Path, "-c", `printf '\nFESTIVAL_ZDOTDIR=%s\n' "${ZDOTDIR:-$HOME}"`)
		if err != nil {
			return nil, err
		}
		const marker = "\nFESTIVAL_ZDOTDIR="
		at := strings.LastIndex(out, marker)
		if at < 0 {
			return nil, fmt.Errorf("zsh did not report its startup directory")
		}
		dir := strings.TrimSuffix(out[at+len(marker):], "\n")
		if !filepath.IsAbs(dir) || strings.ContainsAny(dir, "\r\n") {
			return nil, fmt.Errorf("ZDOTDIR must be an absolute path")
		}
		return []string{filepath.Join(dir, ".zshrc")}, nil
	}
	return integrationProfiles(shell)
}

func integrationProfiles(shell string) ([]string, error) {
	file, err := ShellRCFile(shell)
	if err != nil {
		return nil, err
	}
	if shell != "bash" {
		return []string{file}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	// Bash reads the first existing login file. Source the same managed helper
	// there as well as in .bashrc so Terminal.app and non-login terminals work.
	for _, name := range []string{".bash_profile", ".bash_login", ".profile"} {
		path := filepath.Join(home, name)
		if _, err := os.Stat(path); err == nil {
			return []string{file, path}, nil
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	return []string{file, filepath.Join(home, ".bash_profile")}, nil
}

type integrationBridgeStatus struct {
	Provider      string `json:"provider"`
	Installed     bool   `json:"installed"`
	InstallStatus string `json:"install_status"`
	// ToolPresent is nil when the obey build predates the field; the provider
	// is then treated as required, which matches the old behaviour.
	ToolPresent *bool `json:"tool_present"`
}

// codexItem is the codex row of a bridge status read, when the read worked.
func codexItem(status []integrationBridgeStatus, err error) (integrationBridgeStatus, bool) {
	if err != nil {
		return integrationBridgeStatus{}, false
	}
	for _, item := range status {
		if item.Provider == "codex" {
			return item, true
		}
	}
	return integrationBridgeStatus{}, false
}

func codexCurrent(item integrationBridgeStatus) bool {
	return item.Installed && item.InstallStatus == "current"
}

var bridgeProviderNames = map[string]string{"claude-code": "Claude Code", "codex": "Codex", "grok": "Grok"}

func reconcileBridge(ctx context.Context, r *IntegrationReport, check bool) {
	path, err := ResolveTool(ctx, "obey")
	if err != nil {
		return
	}
	read := func() ([]integrationBridgeStatus, error) {
		out, err := shellsetup.Run(ctx, path, "bridge", "status", "--json")
		if err != nil {
			return nil, err
		}
		var status []integrationBridgeStatus
		err = json.Unmarshal([]byte(out), &status)
		return status, err
	}
	status, err := read()
	firstReadOK := err == nil
	codexBefore, codexSeen := codexItem(status, err)
	// A provider whose tool is not installed on this machine is not required:
	// obey skips it on purpose, and it is picked up on a later run once the
	// tool appears.
	current := func() ([]string, bool) {
		if err != nil || len(status) == 0 {
			return nil, false
		}
		byProvider := map[string]integrationBridgeStatus{}
		for _, item := range status {
			if _, ok := bridgeProviderNames[item.Provider]; ok {
				byProvider[item.Provider] = item
			}
		}
		var ready []string
		for _, provider := range []string{"claude-code", "codex", "grok"} {
			item, ok := byProvider[provider]
			if !ok {
				return nil, false
			}
			if item.ToolPresent != nil && !*item.ToolPresent {
				continue
			}
			if !item.Installed || item.InstallStatus != "current" {
				return nil, false
			}
			ready = append(ready, bridgeProviderNames[provider])
		}
		return ready, true
	}
	if _, ok := current(); !ok && endedByTime(ctx, err) {
		r.addTimedOut("bridge", path, timedOutMessage)
		return
	}
	if _, ok := current(); !ok && !check {
		if _, err := shellsetup.Run(ctx, path, "bridge", "install", "all", "--scope", "user"); err != nil {
			if endedByTime(ctx, err) {
				r.addTimedOut("bridge", path, timedOutMessage)
				return
			}
			r.add("bridge", "failed", "Provider hook setup failed: "+err.Error(), path, true)
			return
		}
		r.Changed = true
		status, err = read()
		if codexAfter, ok := codexItem(status, err); firstReadOK && ok &&
			(codexAfter.ToolPresent == nil || *codexAfter.ToolPresent) &&
			codexCurrent(codexAfter) && (!codexSeen || !codexCurrent(codexBefore)) {
			r.CodexHooksChanged = true
		}
	}
	ready, ok := current()
	if !ok && endedByTime(ctx, err) {
		r.addTimedOut("bridge", path, timedOutMessage)
		return
	}
	if !ok {
		r.add("bridge", "stale", "Provider hooks need setup or repair.", path, true)
		return
	}
	if len(ready) == 0 {
		r.add("bridge", "ready", "No Claude Code, Codex or Grok found yet. Obey hooks are added when one is installed.", path, false)
		return
	}
	r.add("bridge", "ready", joinNames(ready)+" "+haveVerb(len(ready))+" current Obey hooks.", path, false)
}

func joinNames(names []string) string {
	switch len(names) {
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func haveVerb(n int) string {
	if n == 1 {
		return "has"
	}
	return "have"
}
