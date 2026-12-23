package app

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"time"

	errpkg "github.com/Obedience-Corp/festival-installer/internal/errors"
	"github.com/Obedience-Corp/festival-installer/internal/installer"
	"github.com/Obedience-Corp/festival-installer/internal/release"
	"github.com/Obedience-Corp/festival-installer/internal/source"
	"github.com/Obedience-Corp/festival-installer/internal/state"
	"github.com/Obedience-Corp/festival-installer/internal/state/receipts"
)

const officialSuiteRepo = "https://github.com/Obedience-Corp/festival.git"

// LookupLatestSuite is the channel-latest suite version from the official
// git repo. Tests replace it. Must not create installer home.
var LookupLatestSuite = lookupLatestSuiteGit

// UpdateOptions configure a suite update.
type UpdateOptions struct {
	ChannelOverride string
	Verify          source.VerifyOptions
	Progress        ProgressFunc
	Force           bool
	// PackageOutput receives a package manager's own output.
	PackageOutput io.Writer
	// NoRestart suppresses the obey service restart an upgraded update would
	// otherwise run. It is a no-op for the suite: nothing supervises camp,
	// fest, or festival.
	NoRestart bool
}

// UpdateFestival upgrades the festival suite to channel-latest when needed.
// Returns a human warning (receipt/live skew or unmanaged guidance) as the second value.
func UpdateFestival(ctx context.Context, opts UpdateOptions) (UpdateResult, string, error) {
	result, warning, err := updateFestival(ctx, opts)
	if err == nil && result.Action != "absent" && result.Starter == nil {
		result.Starter = SetupStarter(ctx, "")
	}
	if err == nil && result.Action != "absent" {
		result.Integrations = integrationAfterInstall(ctx, false)
		warning = appendWarning(warning, IntegrationNote(result.Integrations))
	}
	return result, warning, err
}

func updateFestival(ctx context.Context, opts UpdateOptions) (UpdateResult, string, error) {
	if err := ctx.Err(); err != nil {
		return UpdateResult{}, "", errpkg.Wrap("E_UPDATE_CTX", err, "context cancelled")
	}

	// Resolve self-placement up front so it is reported regardless of which
	// action the update ends up taking.
	selfPlacement, selfPath, err := ResolveSelf(ctx)
	if err != nil {
		return UpdateResult{}, "", err
	}

	// A package-owned suite never plants ~/.obey/installer from update
	// (including --force: tell the user to `festival install --force`).
	origin, _ := DetectSuite(ctx)
	if !managedToolchain(ctx) && packageOwnsSuite(origin) {
		return packageUpdateResult(ctx, opts, origin, selfPlacement, selfPath)
	}

	rec, found, err := ReadFestivalReceipt(ctx)
	if err != nil {
		return UpdateResult{}, "", err
	}
	if !found {
		if managedToolchain(ctx) {
			return installManagedUpdate(ctx, "festival", opts)
		}
		res, warning, herr := handleUnmanaged(ctx)
		res.SelfPlacement = selfPlacement
		res.SelfPath = selfPath
		return res, warning, herr
	}

	channel := rec.Channel
	if opts.ChannelOverride != "" {
		channel = opts.ChannelOverride
	}
	if channel == "" {
		channel = "stable"
	}
	if err := ValidateChannel(channel); err != nil {
		return UpdateResult{}, "", err
	}

	installedVersion := rec.Version
	warning := suiteReceiptSkew(ctx, installedVersion)

	report(opts.Progress, ProgressEvent{Stage: "resolve", Package: FestivalPackageID, Percent: 0.1, Message: "checking for updates"})

	manifest, err := loadFreshPackageManifest(ctx, rec.Source, FestivalPackageID, opts.Verify)
	if err != nil {
		return UpdateResult{}, warning, err
	}
	latest, err := installer.SelectRelease(manifest, channel)
	if err != nil {
		return UpdateResult{}, warning, err
	}

	if !installer.VersionLess(installedVersion, latest.Version) {
		return UpdateResult{Package: FestivalPackageID, Action: "current", Version: installedVersion, SelfPlacement: selfPlacement, SelfPath: selfPath}, warning, nil
	}

	res, err := installFestival(ctx, InstallOptions{
		Channel:            channel,
		Source:             rec.Source,
		Verify:             opts.Verify,
		Progress:           opts.Progress,
		sourceAlreadyFresh: true,
	})
	if err != nil {
		return UpdateResult{}, warning, err
	}
	selfReplaced := false
	if selfPlacement != SelfManaged {
		warning = appendWarning(warning, SelfSkippedNote(selfPlacement, selfPath))
	} else {
		for _, f := range res.Files {
			if filepath.Base(f) == executableName(selfBinaryName) {
				selfReplaced = true
				break
			}
		}
	}
	return UpdateResult{
		Package:       FestivalPackageID,
		Action:        "upgraded",
		Version:       res.Version,
		From:          installedVersion,
		SelfPlacement: selfPlacement,
		SelfPath:      selfPath,
		SelfReplaced:  selfReplaced,
		Starter:       res.Starter,
	}, warning, nil
}

// readReceipt loads a receipt by package id if state.db already exists. A
// missing home or a missing row is (zero, false, nil), never an error, so
// read-only callers never create the database.
func readReceipt(ctx context.Context, packageID string) (receipts.Receipt, bool, error) {
	home, err := state.Home(ctx)
	if err != nil {
		return receipts.Receipt{}, false, err
	}
	db, ok, err := state.OpenDBIfExists(ctx, home)
	if err != nil {
		return receipts.Receipt{}, false, err
	}
	if !ok {
		return receipts.Receipt{}, false, nil
	}
	defer func() { _ = db.Close(ctx) }()
	rec, err := receipts.Get(ctx, db.Raw(), packageID)
	if errors.Is(err, receipts.ErrNotFound) {
		return receipts.Receipt{}, false, nil
	}
	if err != nil {
		return receipts.Receipt{}, false, err
	}
	return rec, true, nil
}

// ReadFestivalReceipt loads the suite receipt if present.
func ReadFestivalReceipt(ctx context.Context) (receipts.Receipt, bool, error) {
	return readReceipt(ctx, FestivalPackageID)
}

func packageUpdateResult(ctx context.Context, opts UpdateOptions, origin SuiteOrigin, selfPlacement SelfPlacement, selfPath string) (UpdateResult, string, error) {
	report(opts.Progress, ProgressEvent{Stage: "resolve", Package: FestivalPackageID, Percent: 0.1, Message: "checking for updates"})
	res := UpdateResult{
		Package:       FestivalPackageID,
		Action:        "package",
		Version:       stripVersionPrefix(origin.Version),
		Upgrade:       origin.Upgrade,
		SelfPlacement: selfPlacement,
		SelfPath:      selfPath,
	}
	channel := origin.RelChannel
	if opts.ChannelOverride != "" {
		channel = opts.ChannelOverride
	}
	if channel == "" {
		channel = "stable"
	}
	if latest, err := LookupLatestSuite(ctx, channel); err == nil {
		res.Latest = stripVersionPrefix(latest)
	}
	warning := packageUpdateWarning(res.Version, res.Latest, origin.Upgrade)
	return res, warning, nil
}

func packageUpdateWarning(installed, latest, upgrade string) string {
	var b strings.Builder
	if latest != "" && installed != "" && installer.VersionLess(installed, latest) {
		b.WriteString("update available: ")
		b.WriteString(installed)
		b.WriteString(" -> ")
		b.WriteString(latest)
	} else if latest != "" && installed != "" && !installer.VersionLess(latest, installed) {
		b.WriteString("already current at ")
		b.WriteString(installed)
	}
	if upgrade != "" {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("upgrade with: ")
		b.WriteString(upgrade)
	}
	return b.String()
}

func stripVersionPrefix(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}

func lookupLatestSuiteGit(ctx context.Context, channel string) (string, error) {
	if channel == "" {
		channel = "stable"
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return release.NewResolver().LatestVersion(ctx, officialSuiteRepo, channel)
}

func handleUnmanaged(ctx context.Context) (UpdateResult, string, error) {
	r, err := ResolveWhich(ctx, "camp")
	if err != nil {
		return UpdateResult{Package: FestivalPackageID, Action: "absent"},
			"festival is not installed; run `festival install festival`", nil
	}
	loc := r.Path
	if loc == "" {
		loc = r.Managed
	}
	warning := "camp/fest are installed but not managed by festival (found at " + loc + "). " +
		"Refusing to modify an external install. Run `festival which camp --show-all` or `festival doctor` to inspect."
	return UpdateResult{Package: FestivalPackageID, Action: "unmanaged"}, warning, nil
}

func suiteReceiptSkew(ctx context.Context, receiptVersion string) string {
	binDir, err := state.BinDir(ctx)
	if err != nil {
		return ""
	}
	_, bundle, _, ok := probeVersionJSON(ctx, filepath.Join(binDir, executableName("camp")), "camp")
	bundle = stripVersionPrefix(bundle)
	if !ok || !LooksLikeVersion(bundle) || bundle == stripVersionPrefix(receiptVersion) {
		return ""
	}
	return "receipt reports festival " + receiptVersion + " but the managed camp shipped in festival " + bundle +
		"; comparing the receipt version against the channel"
}

// LooksLikeVersion reports whether s is a plausible dotted version number: at
// least three dot-separated parts with an all-numeric first part. It judges the
// normalized form ParseToolVersion produces, not raw probe output, so a leading
// v is a parser concern and not an acceptance rule.
func LooksLikeVersion(s string) bool {
	parts := strings.SplitN(s, ".", 3)
	if len(parts) < 3 {
		return false
	}
	return parts[0] != "" && strings.IndexFunc(parts[0], func(r rune) bool { return r < '0' || r > '9' }) == -1
}
