package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Obedience-Corp/festival-installer/internal/app"
	errpkg "github.com/Obedience-Corp/festival-installer/internal/errors"
	"github.com/Obedience-Corp/festival-installer/internal/installer"
	"github.com/Obedience-Corp/festival-installer/internal/jsonout"
	"github.com/Obedience-Corp/festival-installer/internal/launch"
	"github.com/Obedience-Corp/festival-installer/internal/source"
	"github.com/Obedience-Corp/festival-installer/internal/textsafe"
)

func NewUpdateCommand() *cobra.Command {
	var channel string
	var asJSON bool
	var allowUnverified bool
	var force bool
	var noRestart bool
	var all bool
	cmd := &cobra.Command{
		Use:   "update [festival|camp|fest|obey|obey-voice|app|namespace/camp-plugin|namespace/fest-plugin]",
		Short: "Update an installed package, or all managed packages with --all",
		Long: "update brings the installed festival suite (camp + fest) to the channel-latest release.\n\n" +
			"The target argument is optional and defaults to \"festival\", which updates the whole\n" +
			"suite. camp and fest are accepted as aliases: they are not published independently, so\n" +
			"passing either one still updates the whole suite and prints a notice saying so.\n\n" +
			"A package-manager install (AUR, Homebrew, npm) is never replaced with ~/.obey/installer.\n" +
			"When a newer suite exists and stdout is a TTY, update runs the package-manager command\n" +
			"(for example `yay -Syu festival-bin`) so camp, fest, and this hub upgrade together.\n" +
			"--json and non-TTY invocations print the command instead of running it.\n\n" +
			"--no-restart applies to obey only. An obey restart marks every live session failed, so a\n" +
			"caller with running sessions installs the new binaries and defers the restart; the result\n" +
			"reports service.deferred and names the restart command. A daemon that was not running is\n" +
			"started on the new version instead of restarted, and nothing is deferred. The flag is\n" +
			"accepted and ignored for festival, camp, and fest.\n\n" +
			"app updates Festival App in the format it was installed with when a newer stable release exists. " +
			"A copy the App updated itself is reported, never replaced with an older release. Quit Festival App before updating it.",
		ValidArgs: []string{"festival", "camp", "fest", "obey", "obey-voice", "app"},
		Args:      cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if all {
				if len(args) != 0 || channel != "" || force {
					return errpkg.New("E_UPDATE_ALL_OPTIONS", "--all cannot be combined with a target, --channel or --force; each package retains its channel and owner")
				}
				return runUpdateAll(cmd, source.DefaultVerifyOptions(cmd.ErrOrStderr(), allowUnverified), asJSON)
			}
			target := "festival"
			if len(args) == 1 {
				target = args[0]
			}
			vo := source.DefaultVerifyOptions(cmd.ErrOrStderr(), allowUnverified)
			if app.IsAppTarget(target) {
				return runUpdateApp(cmd, channel, vo, asJSON, force)
			}
			switch target {
			case "festival":
			case "camp", "fest":
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s is part of the festival suite; updating the suite\n", target)
			case "obey":
				return runUpdateObey(cmd, channel, vo, asJSON, noRestart)
			case "obey-voice", app.ObeyVoicePackageID:
				return runUpdateObeyVoice(cmd, channel, vo, asJSON)
			default:
				if _, err := app.ParsePluginTarget(target); err == nil {
					return runUpdatePlugin(cmd, target, channel, vo, asJSON)
				}
				return errpkg.New("E_UPDATE_TARGET", "unknown update target "+target+" (expected suite, obey, obey-voice, app, or a camp-*/fest-* plugin)")
			}
			if channel != "" {
				if err := app.ValidateChannel(channel); err != nil {
					return err
				}
			}
			prog := startUpdateProgress(cmd, asJSON)
			defer prog.Stop()
			vo.WarnWriter = prog.Writer(vo.WarnWriter)
			res, warning, err := updateFestivalFn(cmd.Context(), app.UpdateOptions{
				ChannelOverride: channel,
				Verify:          vo,
				Force:           force,
				Progress:        prog.Func(),
			})
			prog.Stop()
			if err != nil {
				return err
			}
			return finishUpdate(cmd, res, warning, asJSON, true)
		},
	}
	cmd.Flags().StringVar(&channel, "channel", "", "override the release channel (default: the installed channel)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit JSON output")
	cmd.Flags().BoolVar(&all, "all", false, "update all eligible installed packages, retaining channels and deferring Obey restarts")
	cmd.Flags().BoolVar(&allowUnverified, "allow-unverified", false, "allow updating from unsigned content without prompting")
	cmd.Flags().BoolVar(&force, "force", false, "update/install a hub copy even when a package-manager suite is already on PATH")
	cmd.Flags().BoolVar(&noRestart, "no-restart", false,
		"install the new obey binaries without restarting the running daemon")
	return cmd
}

// runUpdateObey is the obey sibling of the suite update body. It never calls
// maybeRunPackageUpgrade: no package manager ships the daemon, so there is no
// package-manager upgrade to hand off to.
func runUpdateObey(cmd *cobra.Command, channel string, vo source.VerifyOptions, asJSON, noRestart bool) error {
	if channel != "" {
		if err := app.ValidateChannel(channel); err != nil {
			return err
		}
	}
	prog := startUpdateProgress(cmd, asJSON)
	defer prog.Stop()
	vo.WarnWriter = prog.Writer(vo.WarnWriter)
	res, warning, err := updateObeyFn(cmd.Context(), app.UpdateOptions{
		ChannelOverride: channel,
		Verify:          vo,
		NoRestart:       noRestart,
		Progress:        prog.Func(),
	})
	prog.Stop()
	if err != nil {
		return err
	}
	return finishUpdate(cmd, res, warning, asJSON, false)
}

func runUpdateObeyVoice(cmd *cobra.Command, channel string, vo source.VerifyOptions, asJSON bool) error {
	prog := startUpdateProgress(cmd, asJSON)
	defer prog.Stop()
	vo.WarnWriter = prog.Writer(vo.WarnWriter)
	res, warning, err := app.UpdateObeyVoice(cmd.Context(), app.UpdateOptions{
		ChannelOverride: channel,
		Verify:          vo,
		Progress:        prog.Func(),
		PackageOutput:   prog.Writer(cmd.ErrOrStderr()),
	})
	prog.Stop()
	if err != nil {
		return err
	}
	return finishUpdate(cmd, res, warning, asJSON, false)
}

// finishUpdate prints the outcome of a suite or obey update. JSON keeps its
// envelope and the "update:" warning line on stderr. Human output is one block:
// the result on stdout, then each note that needs attention on its own line.
func finishUpdate(cmd *cobra.Command, res app.UpdateResult, warning string, asJSON, offerPackageUpgrade bool) error {
	tellWrapNotice(cmd.Context(), cmd.ErrOrStderr(), cmd.ErrOrStderr(), wrapNoticeInteractive(cmd, asJSON), res.Integrations, ackWrapNoticeFn)
	if asJSON {
		var warnings []string
		if warning != "" {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "update: "+warning)
			warnings = []string{warning}
		}
		return jsonout.Success(cmd.OutOrStdout(), "update", res, warnings)
	}
	if err := renderUpdateResult(cmd.OutOrStdout(), res); err != nil {
		return err
	}
	for _, note := range updateNotes(res, warning) {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "note: "+note)
	}
	if offerPackageUpgrade {
		return maybeRunPackageUpgrade(cmd, res)
	}
	return nil
}

// updateSubject is how a package is named in a sentence: the suite is "festival
// suite", the way the person thinks of it, not its catalog id.
func updateSubject(pkgID string) string {
	switch pkgID {
	case app.FestivalPackageID:
		return "festival suite"
	case app.ObeyPackageID:
		return "obey"
	case app.ObeyVoicePackageID:
		return "Obey Voice"
	}
	return textsafe.Line(pkgID)
}

func renderUpdateResult(w io.Writer, res app.UpdateResult) error {
	if notice := res.Starter.Notice(); notice != "" {
		if _, err := fmt.Fprintln(w, textsafe.Block(notice)); err != nil {
			return err
		}
	}
	pkg := updateSubject(res.Package)
	switch res.Action {
	case "upgraded":
		if _, err := fmt.Fprintf(w, "%s upgraded %s -> %s\n", pkg, textsafe.Line(res.From), textsafe.Line(res.Version)); err != nil {
			return err
		}
		if res.SelfReplaced {
			_, err := fmt.Fprintf(w, "festival was updated to %s; restart it to use the new version\n", textsafe.Line(res.Version))
			return err
		}
		return nil
	case "repaired":
		_, err := fmt.Fprintf(w, "%s repaired at %s\n", pkg, textsafe.Line(res.Version))
		return err
	case "current":
		_, err := fmt.Fprintf(w, "%s is up to date (%s)\n", pkg, textsafe.Line(res.Version))
		return err
	case "unmanaged":
		if _, err := fmt.Fprintf(w, "%s is installed outside festival; left untouched\n", pkg); err != nil {
			return err
		}
		if res.Upgrade != "" {
			_, err := fmt.Fprintln(w, textsafe.Block(res.Upgrade))
			return err
		}
		return nil
	case "package":
		return renderPackageUpdate(w, res, pkg)
	default:
		target := "festival"
		if res.Package == app.ObeyPackageID {
			target = "obey"
		} else if res.Package == app.ObeyVoicePackageID {
			target = "obey-voice"
		} else if _, err := app.ParsePluginTarget(res.Package); err == nil {
			target = res.Package
		}
		_, err := fmt.Fprintf(w, "%s is not installed; run `festival install %s`\n", pkg, target)
		return err
	}
}

// renderPackageUpdate reports a package-manager install, which festival never
// replaces: the version story first, then the one command that upgrades it.
func renderPackageUpdate(w io.Writer, res app.UpdateResult, pkg string) error {
	ver := textsafe.Line(res.Version)
	latest := textsafe.Line(res.Latest)
	var b strings.Builder
	switch {
	case latest != "" && ver != "" && installer.VersionLess(ver, latest):
		fmt.Fprintf(&b, "update available: %s -> %s\n", ver, latest)
	case latest != "" && ver != "":
		fmt.Fprintf(&b, "%s is up to date (%s), installed with a package manager\n", pkg, ver)
	default:
		fmt.Fprintf(&b, "%s is installed with a package manager; festival update does not replace it\n", pkg)
	}
	if res.Upgrade != "" {
		fmt.Fprintf(&b, "upgrade with: %s\n", textsafe.Line(res.Upgrade))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func maybeRunPackageUpgrade(cmd *cobra.Command, res app.UpdateResult) error {
	if !app.PackageUpgradeAvailable(res) {
		return nil
	}
	tool, args, ok := app.ParseUpgradeArgv(res.Upgrade)
	if !ok {
		return nil
	}
	if _, err := exec.LookPath(tool); err != nil {
		return nil
	}
	if !cmdStdioIsTTY(cmd) {
		return nil
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "running %s\n", res.Upgrade)
	run := launch.Run(cmd.Context(), launch.Spec{Tool: tool, Args: args, Title: res.Upgrade})
	if run.Err != nil {
		return run.Err
	}
	if run.ExitCode != 0 {
		return errpkg.New("E_UPDATE_PACKAGE", fmt.Sprintf("%s exited %d", res.Upgrade, run.ExitCode))
	}
	_, err := fmt.Fprintln(cmd.OutOrStdout(), "package upgraded; restart festival to use the new hub")
	return err
}

func cmdStdioIsTTY(cmd *cobra.Command) bool {
	in, inOK := cmd.InOrStdin().(*os.File)
	out, outOK := cmd.OutOrStdout().(*os.File)
	if !inOK || !outOK {
		return false
	}
	return term.IsTerminal(int(in.Fd())) && term.IsTerminal(int(out.Fd()))
}

func runUpdatePlugin(cmd *cobra.Command, target, channel string, vo source.VerifyOptions, asJSON bool) error {
	prog := startUpdateProgress(cmd, asJSON)
	defer prog.Stop()
	vo.WarnWriter = prog.Writer(vo.WarnWriter)
	result, warning, err := app.UpdatePlugin(cmd.Context(), target, app.UpdateOptions{ChannelOverride: channel, Verify: vo, Progress: prog.Func()})
	prog.Stop()
	if err != nil {
		return err
	}
	var warnings []string
	if warning != "" {
		warnings = append(warnings, warning)
	}
	if asJSON {
		return jsonout.Success(cmd.OutOrStdout(), "update", result, warnings)
	}
	return renderUpdateResult(cmd.OutOrStdout(), result)
}

func runUpdateApp(cmd *cobra.Command, channel string, vo source.VerifyOptions, asJSON, force bool) error {
	if channel != "" && channel != "stable" {
		return errpkg.New("E_APP_NOT_AVAILABLE", "Festival App is published on the stable channel only")
	}
	var warnings []string
	if force {
		warnings = append(warnings, "--force has no effect for the App")
	}
	opts := app.AppInstallOptions{Verify: vo}
	prog := startUpdateProgress(cmd, asJSON)
	defer prog.Stop()
	if !asJSON {
		opts.Progress = prog.Func()
		if opts.Progress == nil {
			opts.Progress = app.NewTextProgress(cmd.ErrOrStderr(), cmdStdioIsTTY(cmd))
		}
		opts.Output = prog.Writer(cmd.ErrOrStderr())
		opts.Verify.WarnWriter = prog.Writer(opts.Verify.WarnWriter)
	}
	res, err := app.UpdateApp(cmd.Context(), opts)
	prog.Stop()
	if err != nil {
		return err
	}
	if force {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "update: --force has no effect for the App")
	}
	if asJSON {
		warnings = append(warnings, res.Notes...)
		for _, n := range res.Notes {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "update: "+textsafe.Line(n))
		}
		return jsonout.Success(cmd.OutOrStdout(), "update", res, warnings)
	}
	return renderAppResult(cmd.OutOrStdout(), "update", res)
}
