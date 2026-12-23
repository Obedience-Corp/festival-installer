package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Obedience-Corp/festival-installer/internal/artifacts"
	errpkg "github.com/Obedience-Corp/festival-installer/internal/errors"
	"github.com/Obedience-Corp/festival-installer/internal/hosts/shared"
	"github.com/Obedience-Corp/festival-installer/internal/installer"
	"github.com/Obedience-Corp/festival-installer/internal/source"
	"github.com/Obedience-Corp/festival-installer/internal/state"
	"github.com/Obedience-Corp/festival-installer/internal/state/receipts"
)

// ObeyVoicePackageID is the marketplace ID for the Obey Voice terminal app.
const ObeyVoicePackageID = "obedience-corp/obey-voice"

const (
	obeyVoiceBinary       = "obey-voice"
	obeyVoiceStartTimeout = 60 * time.Second
)

// IsObeyVoiceTarget reports whether target names Obey Voice on the command line.
func IsObeyVoiceTarget(target string) bool {
	return target == obeyVoiceBinary || target == ObeyVoicePackageID
}

// InstallObeyVoice installs the Obey Voice terminal app with its speech libraries.
func InstallObeyVoice(ctx context.Context, opts InstallOptions) (InstallResult, error) {
	res, err := installObeyVoice(ctx, opts)
	if err == nil {
		res.Integrations = integrationAfterInstall(ctx, opts.NoIntegrations)
	}
	return res, err
}

func installObeyVoice(ctx context.Context, opts InstallOptions) (InstallResult, error) {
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
	if !opts.Force && !managedToolchain(ctx) {
		external, err := externalObeyVoice(ctx)
		if err != nil {
			return InstallResult{}, err
		}
		if external != "" {
			return InstallResult{}, errpkg.New("E_INSTALL_PACKAGE_CHANNEL",
				"obey-voice is already installed at "+external+"; update it the way it was installed, or pass --force to add a Festival-managed copy")
		}
	}

	report(opts.Progress, ProgressEvent{Stage: "resolve", Package: ObeyVoicePackageID, Percent: 0.05, Message: "resolving Obey Voice"})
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
	vo := source.OptionsForSource(sourceName, opts.Verify)
	if sourceName == state.OfficialSeedKey {
		if err := ensureOfficialSeed(ctx, vo); err != nil {
			coded := errpkg.Wrap("E_MARKETPLACE_SEED", err, "ensure official marketplace")
			return InstallResult{}, &MarketplaceSeedProblem{Err: coded, Fatal: true}
		}
	}
	resolved, err := resolveObeyVoice(ctx, sourceName, channel, vo)
	if err != nil {
		return InstallResult{}, err
	}
	files, err := placeObeyVoice(ctx, home, sourceName, channel, resolved, opts.Progress)
	if err != nil {
		return InstallResult{}, err
	}
	report(opts.Progress, ProgressEvent{Stage: "done", Package: ObeyVoicePackageID, Percent: 1, Message: "Obey Voice ready"})
	return InstallResult{
		Package: ObeyVoicePackageID,
		Version: resolved.version,
		Channel: channel,
		Source:  sourceName,
		Files:   files,
	}, nil
}

func resolveObeyVoice(ctx context.Context, sourceName, channel string, vo source.VerifyOptions) (productResolved, error) {
	bp, err := findProductPackage(ctx, sourceName, ObeyVoicePackageID, vo)
	if err != nil {
		return productResolved{}, err
	}
	resolved, err := resolveProduct(ctx, bp, channel, vo)
	if errors.Is(err, installer.ErrNoArtifactForPlatform) {
		return productResolved{}, errpkg.Wrap("E_NO_ARTIFACT_FOR_PLATFORM", err,
			"Obey Voice is not published for "+runtime.GOOS+"/"+runtime.GOARCH)
	}
	return resolved, err
}

// externalObeyVoice is the obey-voice on PATH that this hub does not manage.
func externalObeyVoice(ctx context.Context) (string, error) {
	binDir, err := state.BinDir(ctx)
	if err != nil {
		return "", err
	}
	path, err := exec.LookPath(obeyVoiceBinary)
	if err != nil || samePath(path, filepath.Join(binDir, executableName(obeyVoiceBinary))) {
		return "", nil
	}
	return path, nil
}

// placeObeyVoice stages the program, its libraries and its notices under one
// receipt. The new program has to start before any installed file changes.
func placeObeyVoice(ctx context.Context, home, sourceName, channel string, r productResolved, progress ProgressFunc) ([]string, error) {
	binDir, err := state.BinDir(ctx)
	if err != nil {
		return nil, err
	}
	db, err := state.OpenDB(ctx, home)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close(ctx) }()
	tx, err := installer.Begin(ctx, db.Raw(), home)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	receipt, err := receipts.Get(ctx, db.Raw(), ObeyVoicePackageID)
	switch {
	case errors.Is(err, receipts.ErrNotFound):
	case err != nil:
		return nil, err
	default:
		if err := validatePluginReceiptVersion(receipt); err != nil {
			return nil, err
		}
		if installer.VersionLess(r.version, receipt.Version) {
			return nil, errpkg.New("E_PRODUCT_DOWNGRADE", "kept Obey Voice "+receipt.Version+"; refusing to replace it with older "+r.version)
		}
	}

	report(progress, ProgressEvent{Stage: "download", Package: ObeyVoicePackageID, Percent: 0.3, Message: "downloading " + r.version})
	archive, err := artifacts.NewDownloader().Download(ctx, r.url, tx.StagingDir())
	if err != nil {
		return nil, err
	}
	report(progress, ProgressEvent{Stage: "verify", Package: ObeyVoicePackageID, Percent: 0.55, Message: "verifying checksum"})
	if err := artifacts.VerifySHA256(ctx, archive, r.sha256); err != nil {
		return nil, err
	}
	extractDir := filepath.Join(tx.StagingDir(), "extracted")
	report(progress, ProgressEvent{Stage: "extract", Package: ObeyVoicePackageID, Percent: 0.7, Message: "extracting archive"})
	if err := extractSuiteArchive(ctx, archive, extractDir, runtime.GOOS); err != nil {
		return nil, err
	}
	payload, members, err := obeyVoicePayload(extractDir)
	if err != nil {
		return nil, err
	}
	if err := checkObeyVoiceStarts(ctx, payload, r.version); err != nil {
		return nil, err
	}

	report(progress, ProgressEvent{Stage: "activate", Package: ObeyVoicePackageID, Percent: 0.9, Message: "activating Obey Voice"})
	files := make([]string, 0, len(members))
	for _, member := range members {
		dst := obeyVoiceDestination(binDir, member)
		if err := checkPluginDestination(ctx, dst, receipt); err != nil {
			return nil, err
		}
		src := filepath.Join(payload, member)
		hash, err := artifacts.SHA256(ctx, src)
		if err != nil {
			return nil, err
		}
		mode := os.FileMode(0o644)
		if member == executableName(obeyVoiceBinary) {
			mode = 0o755
		}
		if err := tx.Stage(ctx, installer.StagedFile{StagedPath: src, DestPath: dst, Sha256: hash, Mode: mode}); err != nil {
			return nil, err
		}
		files = append(files, dst)
	}
	if _, err := tx.Commit(ctx, installer.ReceiptInfo{
		PackageID:   ObeyVoicePackageID,
		Version:     r.version,
		Channel:     channel,
		Source:      sourceName,
		ManifestURL: r.url,
	}); err != nil {
		return nil, err
	}
	removeRetiredObeyVoiceFiles(ctx, receipt, files)
	return files, nil
}

// obeyVoicePayload returns the archive's single top directory and the files in it.
func obeyVoicePayload(extractDir string) (string, []string, error) {
	top, err := os.ReadDir(extractDir)
	if err != nil {
		return "", nil, errpkg.Wrap("E_PRODUCT_LAYOUT", err, "read the Obey Voice archive")
	}
	if len(top) != 1 || !top[0].IsDir() {
		return "", nil, errpkg.New("E_PRODUCT_LAYOUT", "the Obey Voice archive must hold one top directory")
	}
	root := filepath.Join(extractDir, top[0].Name())
	var members []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		members = append(members, rel)
		return nil
	})
	if err != nil {
		return "", nil, errpkg.Wrap("E_PRODUCT_LAYOUT", err, "read the Obey Voice archive")
	}
	if !slices.Contains(members, executableName(obeyVoiceBinary)) {
		return "", nil, errpkg.New("E_PRODUCT_BINARY_MISSING", "binary "+obeyVoiceBinary+" not found in the "+ObeyVoicePackageID+" archive")
	}
	return root, members, nil
}

// obeyVoiceDestination keeps the program and its libraries in the positions the
// loader expects: lib/ beside the program on macOS and Linux, and DLLs beside it
// on Windows. Licenses and the build manifest go where they clutter nothing.
func obeyVoiceDestination(binDir, member string) string {
	dir, _, nested := strings.Cut(member, string(os.PathSeparator))
	switch {
	case !nested && (member == executableName(obeyVoiceBinary) || strings.EqualFold(filepath.Ext(member), ".dll")),
		nested && dir == "lib":
		return filepath.Join(binDir, member)
	default:
		return filepath.Join(binDir, "libexec", obeyVoiceBinary, member)
	}
}

// checkObeyVoiceStarts runs the downloaded program once. A system that is too old
// for the build, or lacks a library it needs, is reported before anything changes.
func checkObeyVoiceStarts(ctx context.Context, payload, version string) error {
	run, cancel := context.WithTimeout(ctx, obeyVoiceStartTimeout)
	defer cancel()
	program := filepath.Join(payload, executableName(obeyVoiceBinary))
	out, err := exec.CommandContext(run, program, "--version").CombinedOutput() //nolint:gosec // checksum-verified release payload
	detail := strings.TrimSpace(string(out))
	if err != nil {
		if ctx.Err() != nil {
			return errpkg.Wrap("E_INSTALL_CTX", ctx.Err(), "context cancelled")
		}
		return errpkg.Wrap("E_PRODUCT_START", err, "Obey Voice "+version+" does not start on this system, so nothing was installed: "+detail)
	}
	if !slices.Contains(strings.Fields(detail), "v"+version) {
		return errpkg.New("E_PRODUCT_VERSION", "the Obey Voice "+version+" archive reports "+detail)
	}
	return nil
}

// removeRetiredObeyVoiceFiles deletes files the previous version owned and this
// one no longer ships. Files the user changed stay.
func removeRetiredObeyVoiceFiles(ctx context.Context, previous receipts.Receipt, current []string) {
	for _, file := range previous.OwnedFiles {
		if slices.Contains(current, file.Path) || checkPluginDestination(ctx, file.Path, previous) != nil {
			continue
		}
		_ = shared.RemoveByRecord(ctx, file)
	}
}

// isObeyVoicePayloadPath accepts only the directories obeyVoiceDestination uses.
// Comparing resolved paths also refuses a symlinked directory that escapes them.
func isObeyVoicePayloadPath(path, binDir string) bool {
	parent, root := resolvePath(filepath.Dir(path)), resolvePath(binDir)
	notices := filepath.Join(root, "libexec", obeyVoiceBinary)
	return parent == filepath.Join(root, "lib") || parent == notices || parent == filepath.Join(notices, "licenses")
}

func pruneObeyVoiceDirs(binDir string) {
	notices := filepath.Join(binDir, "libexec", obeyVoiceBinary)
	for _, dir := range []string{filepath.Join(binDir, "lib"), filepath.Join(notices, "licenses"), notices, filepath.Join(binDir, "libexec")} {
		_ = os.Remove(dir)
	}
}

// UpdateObeyVoice brings a Festival-managed Obey Voice to channel-latest, or
// restores missing files at the same version.
func UpdateObeyVoice(ctx context.Context, opts UpdateOptions) (UpdateResult, string, error) {
	if err := ctx.Err(); err != nil {
		return UpdateResult{}, "", errpkg.Wrap("E_UPDATE_CTX", err, "context cancelled")
	}
	receipt, found, err := readReceipt(ctx, ObeyVoicePackageID)
	if err != nil {
		return UpdateResult{}, "", err
	}
	result := UpdateResult{Package: ObeyVoicePackageID, Action: "absent"}
	if !found {
		if managedToolchain(ctx) {
			return installManagedUpdate(ctx, obeyVoiceBinary, opts)
		}
		external, err := externalObeyVoice(ctx)
		if err != nil {
			return UpdateResult{}, "", err
		}
		if external != "" {
			result.Action = "unmanaged"
			result.Upgrade = "found at " + external + "; update it the way it was installed"
		}
		return result, "", nil
	}
	if err := validatePluginReceiptVersion(receipt); err != nil {
		return UpdateResult{}, "", err
	}
	intact, err := pluginReceiptIntact(ctx, receipt)
	if err != nil {
		return UpdateResult{}, "", err
	}
	channel := receipt.Channel
	if opts.ChannelOverride != "" {
		channel = opts.ChannelOverride
	}
	if channel == "" {
		channel = "stable"
	}
	if err := ValidateChannel(channel); err != nil {
		return UpdateResult{}, "", err
	}
	report(opts.Progress, ProgressEvent{Stage: "resolve", Package: ObeyVoicePackageID, Percent: 0.1, Message: "checking for updates"})
	resolved, err := resolveObeyVoice(ctx, receipt.Source, channel, source.OptionsForSource(receipt.Source, opts.Verify))
	if err != nil {
		return UpdateResult{}, "", err
	}
	result.Version, result.Latest = receipt.Version, resolved.version
	newer := installer.VersionLess(receipt.Version, resolved.version)
	if !newer && (intact || installer.VersionLess(resolved.version, receipt.Version)) {
		result.Action = "current"
		return result, "", nil
	}
	home, err := state.Home(ctx)
	if err != nil {
		return UpdateResult{}, "", err
	}
	if _, err := placeObeyVoice(ctx, home, receipt.Source, channel, resolved, opts.Progress); err != nil {
		return UpdateResult{}, "", err
	}
	result.Action, result.From, result.Version = "upgraded", receipt.Version, resolved.version
	if !newer {
		result.Action = "repaired"
	}
	return result, "", nil
}
