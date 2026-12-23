package app

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	errpkg "github.com/Obedience-Corp/festival-installer/internal/errors"
	"github.com/Obedience-Corp/festival-installer/internal/state"
)

// packageStep is one package-manager command. An optional step may fail.
type packageStep struct {
	args     []string
	optional bool
}

// obeyVoiceManager is a package manager that publishes Obey Voice.
type obeyVoiceManager struct {
	flavor                     PackageFlavor
	name, tool                 string
	install, update, uninstall []packageStep
}

var obeyVoiceManagers = []obeyVoiceManager{
	{
		flavor: FlavorHomebrew, name: "Homebrew", tool: "brew",
		install:   []packageStep{{args: []string{"install", "obedience-corp/tap/obey-voice"}}},
		update:    []packageStep{{args: []string{"update"}}, {args: []string{"upgrade", "obedience-corp/tap/obey-voice"}}},
		uninstall: []packageStep{{args: []string{"uninstall", "obedience-corp/tap/obey-voice"}}},
	},
	{
		flavor: FlavorScoop, name: "Scoop", tool: "scoop",
		install: []packageStep{
			// Scoop reports an error for a bucket that is already there.
			{args: []string{"bucket", "add", "obedience", "https://github.com/Obedience-Corp/scoop-bucket"}, optional: true},
			{args: []string{"install", "obedience/obey-voice"}},
		},
		update:    []packageStep{{args: []string{"update"}}, {args: []string{"update", "obey-voice"}}},
		uninstall: []packageStep{{args: []string{"uninstall", "obey-voice"}}},
	},
}

func obeyVoiceManagerFor(flavor PackageFlavor) (obeyVoiceManager, bool) {
	for _, manager := range obeyVoiceManagers {
		if manager.flavor == flavor {
			return manager, true
		}
	}
	return obeyVoiceManager{}, false
}

// ObeyVoiceCopy is an obey-voice on PATH that Festival did not place. Flavor is
// empty when no supported package manager owns it.
type ObeyVoiceCopy struct {
	Path   string
	Flavor PackageFlavor
}

func (c ObeyVoiceCopy) manager() (obeyVoiceManager, bool) { return obeyVoiceManagerFor(c.Flavor) }

// describe is where the copy came from, for a sentence.
func (c ObeyVoiceCopy) describe() string {
	if manager, ok := c.manager(); ok {
		return "through " + manager.name + " (" + c.Path + ")"
	}
	return "at " + c.Path
}

// externalObeyVoice finds the obey-voice on PATH that this hub does not manage.
func externalObeyVoice(ctx context.Context) (ObeyVoiceCopy, bool, error) {
	binDir, err := state.BinDir(ctx)
	if err != nil {
		return ObeyVoiceCopy{}, false, err
	}
	path, err := exec.LookPath(obeyVoiceBinary)
	if err != nil || samePath(path, filepath.Join(binDir, executableName(obeyVoiceBinary))) {
		return ObeyVoiceCopy{}, false, nil
	}
	found := ObeyVoiceCopy{Path: path}
	if prefix, ok := brewPrefixFor(path); ok && pathIsUnder(resolvePath(path), filepath.Join(prefix, "Cellar", obeyVoiceBinary)) {
		found.Flavor = FlavorHomebrew
	} else if scoopOwnsApp(path, obeyVoiceBinary) {
		found.Flavor = FlavorScoop
	}
	return found, true, nil
}

var obeyVoiceVersionLine = regexp.MustCompile(`(?m)\bversion v?(\d+\.\d+\.\d+\S*)`)

func obeyVoiceVersionAt(ctx context.Context, path string) string {
	out, err := probeOnce(ctx, path, "--version")
	if err != nil {
		return ""
	}
	if match := obeyVoiceVersionLine.FindSubmatch(out); match != nil {
		return string(match[1])
	}
	return ""
}

// run passes the manager's own output through, so the user sees what it does.
func (m obeyVoiceManager) run(ctx context.Context, steps []packageStep, output io.Writer) error {
	tool, err := exec.LookPath(m.tool)
	if err != nil {
		return errpkg.New("E_PACKAGE_MANAGER_MISSING", m.name+" is not on PATH")
	}
	if output == nil {
		output = io.Discard
	}
	for _, step := range steps {
		line := m.tool + " " + strings.Join(step.args, " ")
		_, _ = io.WriteString(output, "running "+line+"\n")
		var captured bytes.Buffer
		command := exec.CommandContext(ctx, tool, step.args...) //nolint:gosec // fixed package-manager commands
		// One writer for both streams, so exec never writes to it concurrently.
		combined := io.MultiWriter(output, &captured)
		command.Stdout, command.Stderr = combined, combined
		if err := command.Run(); err != nil {
			if ctx.Err() != nil {
				return errpkg.Wrap("E_PACKAGE_MANAGER_CTX", ctx.Err(), line+" was cancelled")
			}
			if !step.optional {
				return errpkg.Wrap("E_PACKAGE_MANAGER_FAILED", err, line+" failed: "+lastLine(captured.String()))
			}
		}
		// Scoop skips an app that is running and still exits 0.
		if m.flavor == FlavorScoop && strings.Contains(captured.String(), "are still running. Close them and try again.") {
			return errpkg.New("E_OBEY_VOICE_RUNNING", "Obey Voice is running, so Scoop left it unchanged; quit it and try again")
		}
	}
	return nil
}

// installObeyVoiceWith has the named package manager install Obey Voice, which
// then stays that manager's to update and remove.
func installObeyVoiceWith(ctx context.Context, name string, opts InstallOptions) (InstallResult, error) {
	manager, ok := obeyVoiceManagerFor(PackageFlavor(name))
	if !ok {
		return InstallResult{}, errpkg.New("E_INSTALL_WITH", "--with accepts homebrew or scoop")
	}
	if opts.Channel != "" && opts.Channel != "stable" {
		return InstallResult{}, errpkg.New("E_INSTALL_WITH", manager.name+" publishes the stable channel only")
	}
	if _, managed, err := readReceipt(ctx, ObeyVoicePackageID); err != nil {
		return InstallResult{}, err
	} else if managed {
		return InstallResult{}, errpkg.New("E_INSTALL_WITH",
			"Festival already manages Obey Voice; run `festival uninstall obey-voice` first to move it to "+manager.name)
	}
	if err := refuseExistingObeyVoice(ctx); err != nil {
		return InstallResult{}, err
	}
	if err := manager.run(ctx, manager.install, opts.PackageOutput); err != nil {
		return InstallResult{}, err
	}
	found, ok, err := externalObeyVoice(ctx)
	if err != nil {
		return InstallResult{}, err
	}
	if !ok {
		return InstallResult{}, errpkg.New("E_PACKAGE_MANAGER_FAILED",
			manager.name+" finished, but obey-voice is not on PATH; see its output above")
	}
	return InstallResult{Package: ObeyVoicePackageID, Channel: "stable", Source: string(manager.flavor),
		Version: obeyVoiceVersionAt(ctx, found.Path), Files: []string{found.Path}}, nil
}

func refuseExistingObeyVoice(ctx context.Context) error {
	found, ok, err := externalObeyVoice(ctx)
	if err != nil || !ok {
		return err
	}
	next := "update it the way it was installed"
	if _, managed := found.manager(); managed {
		next = "run `festival update obey-voice` to update it"
	}
	return errpkg.New("E_INSTALL_PACKAGE_CHANNEL", "Obey Voice is already installed "+found.describe()+"; "+next)
}

// updateExternalObeyVoice has the owning package manager update its own copy.
func updateExternalObeyVoice(ctx context.Context, opts UpdateOptions) (UpdateResult, error) {
	result := UpdateResult{Package: ObeyVoicePackageID, Action: "absent"}
	found, ok, err := externalObeyVoice(ctx)
	if err != nil || !ok {
		return result, err
	}
	manager, ok := found.manager()
	if !ok {
		result.Action = "unmanaged"
		result.Upgrade = "found " + found.describe() + "; update it the way it was installed"
		return result, nil
	}
	if opts.ChannelOverride != "" && opts.ChannelOverride != "stable" {
		return UpdateResult{}, errpkg.New("E_UPDATE_CHANNEL", manager.name+" publishes the stable channel only")
	}
	before := obeyVoiceVersionAt(ctx, found.Path)
	if err := manager.run(ctx, manager.update, opts.PackageOutput); err != nil {
		return UpdateResult{}, err
	}
	result.Action, result.Version = "current", obeyVoiceVersionAt(ctx, found.Path)
	if result.Version != before {
		result.Action, result.From = "upgraded", before
	}
	return result, nil
}

// UninstallObeyVoice removes a Festival-managed copy, or has the owning package
// manager remove its own.
func UninstallObeyVoice(ctx context.Context, output io.Writer) (UninstallResult, error) {
	_, managed, err := readReceipt(ctx, ObeyVoicePackageID)
	if err != nil {
		return UninstallResult{}, err
	}
	if managed {
		return UninstallPackage(ctx, ObeyVoicePackageID)
	}
	found, ok, err := externalObeyVoice(ctx)
	if err != nil {
		return UninstallResult{}, err
	}
	if !ok {
		return UninstallPackage(ctx, ObeyVoicePackageID)
	}
	manager, ok := found.manager()
	if !ok {
		return UninstallResult{Package: ObeyVoicePackageID,
			Note: "Obey Voice was found " + found.describe() + "; Festival did not install it, so remove it the way it was installed"}, nil
	}
	if err := manager.run(ctx, manager.uninstall, output); err != nil {
		return UninstallResult{}, err
	}
	if fileExists(found.Path) {
		return UninstallResult{}, errpkg.New("E_PACKAGE_MANAGER_FAILED",
			manager.name+" finished, but "+found.Path+" is still there; see its output above")
	}
	return UninstallResult{Package: ObeyVoicePackageID, Removed: []string{found.Path}}, nil
}

// externalObeyVoiceEntry lists a package-manager copy beside Festival's own packages.
func externalObeyVoiceEntry(ctx context.Context) (ListEntry, bool) {
	found, ok, err := externalObeyVoice(ctx)
	if err != nil || !ok || found.Flavor == "" {
		return ListEntry{}, false
	}
	return ListEntry{PackageID: ObeyVoicePackageID, Version: obeyVoiceVersionAt(ctx, found.Path), Channel: "stable",
		Source: string(found.Flavor), Origin: "package"}, true
}
