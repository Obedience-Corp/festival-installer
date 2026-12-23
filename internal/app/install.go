package app

import (
	"context"
	"io"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Obedience-Corp/festival-installer/internal/artifacts"
	errpkg "github.com/Obedience-Corp/festival-installer/internal/errors"
	"github.com/Obedience-Corp/festival-installer/internal/hosts/shared"
	"github.com/Obedience-Corp/festival-installer/internal/installer"
	"github.com/Obedience-Corp/festival-installer/internal/metadata"
	"github.com/Obedience-Corp/festival-installer/internal/source"
	"github.com/Obedience-Corp/festival-installer/internal/state"
)

// selfBinaryName is the managed name of the hub itself. Entries naming it are
// placed last so a failure during suite placement never leaves camp and fest
// stale beside a newer hub.
const selfBinaryName = "festival"

// orderEntriesSelfLast reorders install entries so any entry naming the hub
// itself lands after every other entry, regardless of manifest order.
func orderEntriesSelfLast(entries []metadata.InstallEntry) []metadata.InstallEntry {
	ordered := make([]metadata.InstallEntry, 0, len(entries))
	var deferred []metadata.InstallEntry
	for _, e := range entries {
		if isSelfEntry(e) {
			deferred = append(deferred, e)
			continue
		}
		ordered = append(ordered, e)
	}
	return append(ordered, deferred...)
}

func isSelfEntry(entry metadata.InstallEntry) bool {
	name := entryExecutableName(entry)
	return name == selfBinaryName || strings.EqualFold(name, selfBinaryName+".exe")
}

// Windows suite releases are ZIP archives; Unix suite releases are tarballs.
// SelectArtifact has already chosen the artifact for the running platform.
func extractSuiteArchive(ctx context.Context, archivePath, extractDir, goos string) error {
	if goos == "windows" {
		return artifacts.ExtractZip(ctx, archivePath, extractDir)
	}
	return artifacts.ExtractTarGz(ctx, archivePath, extractDir)
}

func suiteBinaryNames(entry metadata.InstallEntry, goos string) (source, destination string) {
	source = executableNameForOS(entry.Source, goos)
	destination = entry.ExecutableName
	if destination == "" {
		destination = entry.Source
	}
	return source, executableNameForOS(destination, goos)
}

// InstallOptions configure a suite or plugin install.
type InstallOptions struct {
	PackageID string // optional exact marketplace identity for a plugin selector

	// NoIntegrations remembers the user's advanced opt-out from shell setup.
	NoIntegrations bool
	Channel        string
	// Source overrides the configured marketplace. Updates use the receipt's
	// source here so resolution and activation remain provenance-consistent.
	Source   string
	Verify   source.VerifyOptions
	Progress ProgressFunc
	Force    bool
	// With names the package manager that installs and then owns Obey Voice.
	With string
	// PackageOutput receives a package manager's own output.
	PackageOutput io.Writer
	// NoRestart suppresses the obey service restart an install over a running
	// daemon would otherwise run. It is a no-op for the suite: nothing
	// supervises camp, fest, or festival.
	NoRestart bool
	// sourceAlreadyFresh is set by UpdateFestival after it refreshes and
	// resolves the same source, avoiding a second network pull during install.
	sourceAlreadyFresh bool
}

// Keep the bootstrap behind the app boundary so every install entry point
// gets the same first-run behavior. The variable also lets app tests exercise
// the empty-home path without cloning the production marketplace.
var ensureOfficialSeed = source.EnsureOfficialSeed

func refusePackageChannel(ctx context.Context, force bool) error {
	if force || managedToolchain(ctx) {
		return nil
	}
	origin, _ := DetectSuite(ctx)
	if !packageOwnsSuite(origin) {
		return nil
	}
	msg := "refusing to plant ~/.obey/installer over a package install"
	if origin.Upgrade != "" {
		msg += "; upgrade with: " + origin.Upgrade
	}
	return errpkg.New("E_INSTALL_PACKAGE_CHANNEL", msg)
}

// InstallFestival installs the camp+fest suite bundle.
func InstallFestival(ctx context.Context, opts InstallOptions) (InstallResult, error) {
	res, err := installFestival(ctx, opts)
	if err == nil {
		res.Integrations = integrationAfterInstall(ctx, opts.NoIntegrations)
	}
	return res, err
}

func installFestival(ctx context.Context, opts InstallOptions) (InstallResult, error) {
	if err := ctx.Err(); err != nil {
		return InstallResult{}, errpkg.Wrap("E_INSTALL_CTX", err, "context cancelled")
	}
	channel := opts.Channel
	if channel == "" {
		channel = "stable"
	}
	if err := ValidateChannel(channel); err != nil {
		return InstallResult{}, err
	}
	if err := refusePackageChannel(ctx, opts.Force); err != nil {
		return InstallResult{}, err
	}
	vo := opts.Verify
	progress := opts.Progress

	report(progress, ProgressEvent{Stage: "resolve", Package: FestivalPackageID, Percent: 0.05, Message: "resolving festival suite"})

	home, err := state.Home(ctx)
	if err != nil {
		return InstallResult{}, err
	}
	cfg, err := state.LoadConfig(ctx, home)
	if err != nil {
		return InstallResult{}, err
	}
	sourceName := opts.Source
	if sourceName == "" {
		sourceName = cfg.Marketplaces.Default
	}
	if sourceName == state.OfficialSeedKey {
		if err := ensureOfficialSeed(ctx, vo); err != nil {
			// Fatal here, unlike on the read paths, but the user still must not
			// see the git chain. The coded error stays in the chain so
			// errpkg.Code and --json keep reporting E_MARKETPLACE_SEED.
			coded := errpkg.Wrap("E_MARKETPLACE_SEED", err, "ensure official marketplace")
			return InstallResult{}, &MarketplaceSeedProblem{Err: coded, Fatal: true}
		}
	}

	var manifest metadata.PackageManifest
	if opts.sourceAlreadyFresh {
		manifest, err = loadPackageManifest(ctx, sourceName, FestivalPackageID, vo)
	} else {
		manifest, err = loadFreshPackageManifest(ctx, sourceName, FestivalPackageID, vo)
	}
	if err != nil {
		return InstallResult{}, err
	}

	rel, err := installer.SelectRelease(manifest, channel)
	if err != nil {
		return InstallResult{}, err
	}
	art, err := installer.SelectArtifact(rel, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return InstallResult{}, err
	}

	binDir, err := state.BinDir(ctx)
	if err != nil {
		return InstallResult{}, err
	}

	db, err := state.OpenDB(ctx, home)
	if err != nil {
		return InstallResult{}, err
	}
	defer func() { _ = db.Close(ctx) }()

	tx, err := installer.Begin(ctx, db.Raw(), home)
	if err != nil {
		return InstallResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	stageDir := tx.StagingDir()
	report(progress, ProgressEvent{Stage: "download", Package: FestivalPackageID, Percent: 0.25, Message: "downloading " + rel.Version})
	archivePath, err := artifacts.NewDownloader().Download(ctx, art.URL, stageDir)
	if err != nil {
		return InstallResult{}, err
	}
	report(progress, ProgressEvent{Stage: "verify", Package: FestivalPackageID, Percent: 0.5, Message: "verifying checksum"})
	if err := artifacts.VerifySHA256(ctx, archivePath, art.Sha256); err != nil {
		return InstallResult{}, err
	}
	extractDir := filepath.Join(stageDir, "extracted")
	report(progress, ProgressEvent{Stage: "extract", Package: FestivalPackageID, Percent: 0.7, Message: "extracting archive"})
	if err := extractSuiteArchive(ctx, archivePath, extractDir, art.OS); err != nil {
		return InstallResult{}, err
	}
	placement, selfPath, err := ResolveSelf(ctx)
	if err != nil {
		return InstallResult{}, err
	}

	report(progress, ProgressEvent{Stage: "activate", Package: FestivalPackageID, Percent: 0.85, Message: "lighting camp & fest"})
	var files []string
	selfSkipped := false
	for _, entry := range orderEntriesSelfLast(rel.Install.Entries) {
		if entry.Kind != "binary" {
			continue
		}
		if isSelfEntry(entry) && placement != SelfManaged {
			selfSkipped = true
			continue
		}
		srcName, destName := suiteBinaryNames(entry, runtime.GOOS)
		if err := shared.ValidateSegment(destName); err != nil {
			return InstallResult{}, err
		}
		stagedBin, err := artifacts.SafeJoin(extractDir, filepath.FromSlash(srcName))
		if err != nil {
			return InstallResult{}, err
		}
		hash, err := artifacts.SHA256(ctx, stagedBin)
		if err != nil {
			return InstallResult{}, err
		}
		dst := filepath.Join(binDir, destName)
		if err := tx.Stage(ctx, installer.StagedFile{StagedPath: stagedBin, DestPath: dst, Sha256: hash, Mode: 0o755}); err != nil {
			return InstallResult{}, err
		}
		files = append(files, dst)
	}

	if _, err := tx.Commit(ctx, installer.ReceiptInfo{
		PackageID:   FestivalPackageID,
		Version:     rel.Version,
		Channel:     channel,
		Source:      sourceName,
		ManifestURL: art.URL,
	}); err != nil {
		return InstallResult{}, err
	}

	starter := SetupStarter(ctx, filepath.Join(binDir, executableName("camp")))
	report(progress, ProgressEvent{Stage: "done", Package: FestivalPackageID, Percent: 1, Message: "festival suite ready"})
	return InstallResult{
		Package:       FestivalPackageID,
		Version:       rel.Version,
		Channel:       channel,
		Source:        sourceName,
		Files:         files,
		SelfPlacement: placement,
		SelfPath:      selfPath,
		SelfSkipped:   selfSkipped,
		Starter:       starter,
	}, nil
}

// InstallTarget installs festival suite or a camp-*/fest-* plugin.
func InstallTarget(ctx context.Context, target string, opts InstallOptions) (InstallResult, error) {
	if IsAppTarget(target) {
		res, err := InstallApp(ctx, AppInstallOptions{Source: opts.Source, Verify: opts.Verify, Progress: opts.Progress})
		return res.installResult(), err
	}
	if IsObeyVoiceTarget(target) {
		return InstallObeyVoice(ctx, opts)
	}
	if strings.Contains(target, "/") {
		selected, err := ParsePluginTarget(target)
		if err != nil {
			return InstallResult{}, err
		}
		opts.PackageID = selected.PackageID
		return InstallPlugin(ctx, selected.Host, selected.Name, opts)
	}
	if host, name, ok := PluginHost(target); ok {
		return InstallPlugin(ctx, host, name, opts)
	}
	switch target {
	case "festival", "camp", "fest":
		return InstallFestival(ctx, opts)
	case "obey":
		return InstallObey(ctx, opts)
	default:
		return InstallResult{}, errpkg.New("E_INSTALL_TARGET", "unknown install target "+target+" (expected festival, camp, fest, obey, obey-voice, app, or a camp-*/fest-* plugin)")
	}
}
