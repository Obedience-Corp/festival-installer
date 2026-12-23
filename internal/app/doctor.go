package app

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"strings"

	"github.com/Obedience-Corp/festival-installer/internal/artifacts"
	"github.com/Obedience-Corp/festival-installer/internal/source"
	"github.com/Obedience-Corp/festival-installer/internal/state"
	"github.com/Obedience-Corp/festival-installer/internal/state/receipts"
	"github.com/Obedience-Corp/festival-installer/internal/verify"
)

// managedBinaries are the binaries the installer places and therefore the ones
// doctor checks for shadowing: the suite, plus the obey product's obey and ob.
// Kept as a constant list rather than derived from the receipt because the
// check must also work on a fresh home where no receipt exists yet, which is
// exactly the first-run case doctor cares about. A name nothing has installed
// costs nothing here: ResolveWhich reports a shadow only when a managed copy
// and a different PATH copy both exist.
var managedBinaries = []string{"camp", "fest", selfBinaryName, obeyBinary, obDeveloperBinary}

// Doctor runs health checks for PATH, sources, receipts, and shadowing.
func Doctor(ctx context.Context) []DoctorCheck {
	// The setup state is resolved once and handed to the checks that need it,
	// so every check grades against the same answer. Its only error is a
	// cancelled context, and the zero state is the right fallback there: the
	// checks themselves surface the cancellation as a failure, so no check can
	// be relaxed into passing by a context that has already been cancelled.
	setup, _ := ResolveSetupState(ctx)
	return []DoctorCheck{
		checkManagedBinOnPath(ctx, setup),
		checkSourcesReachable(ctx),
		checkMarketplaceTrust(ctx),
		checkReceiptsIntegrity(ctx),
		checkPathShadowing(ctx),
	}
}

// DoctorFailed reports whether any check failed. Only DoctorFail counts, so a
// pending-setup check leaves the exit code at zero while a real problem on a
// set-up home still exits nonzero.
func DoctorFailed(checks []DoctorCheck) bool {
	for _, c := range checks {
		if c.Status == DoctorFail {
			return true
		}
	}
	return false
}

func checkManagedBinOnPath(ctx context.Context, setup SetupState) DoctorCheck {
	origin, err := DetectSuite(ctx)
	if err != nil && origin.Kind == OriginAbsent {
		return DoctorCheck{ID: "managed_bin_on_path", Status: DoctorFail, Message: err.Error()}
	}
	return managedBinOnPathFrom(origin, setup)
}

// pendingSetupMessage names both remaining steps rather than only the PATH one,
// because on a home this fresh there is nothing installed for PATH to find yet.
func pendingSetupMessage(binDir string) string {
	pathHint := `eval "$(festival shell-init zsh)"`
	if runtime.GOOS == "windows" {
		pathHint = `festival shell-init powershell | Invoke-Expression`
	}
	msg := `setup not finished: install the suite with "festival install festival", ` +
		"then put the managed bin dir on PATH with " + pathHint
	if binDir != "" {
		msg += " (dir: " + binDir + ")"
	}
	return msg
}

// managedBinOnPathFrom is the pure decision logic behind checkManagedBinOnPath,
// unexported but table-tested directly so the grading can be exercised without
// a filesystem. The pending relaxation is deliberately narrow: it applies only
// when nothing usable was detected at all AND the home has never been set up.
// A leftover install, a shadowed prefix or a home that is past its first run
// still fails, because agents rely on that exit code.
func managedBinOnPathFrom(origin SuiteOrigin, setup SetupState) DoctorCheck {
	c := DoctorCheck{ID: "managed_bin_on_path"}
	switch origin.Kind {
	case OriginPackage:
		label := origin.Prefix
		if origin.Flavor == FlavorAUR {
			label += " (aur festival-bin)"
		} else if origin.Flavor != "" && origin.Flavor != FlavorUnknown {
			label += " (" + string(origin.Flavor) + ")"
		}
		if origin.Dual {
			c.Status = DoctorWarn
			c.Message = "suite on PATH via package: " + label + "; also a hub copy at managed bin"
			return c
		}
		c.Status = DoctorOK
		c.Message = "suite on PATH via package: " + label
		return c
	case OriginManaged:
		if origin.Dual {
			c.Status = DoctorWarn
			c.Message = "managed bin dir is on PATH: " + origin.Prefix + "; also a package copy on PATH"
			return c
		}
		c.Status = DoctorOK
		c.Message = "managed bin dir is on PATH: " + origin.Prefix
		return c
	case OriginLeftover:
		c.Status = DoctorFail
		c.Message = "leftover camp/fest on PATH at " + origin.Prefix + "; see " + docsInstall
		return c
	default:
		if setup.IsFirstRun() {
			c.Status = DoctorPending
			c.Message = pendingSetupMessage(setup.ManagedBin)
			return c
		}
		c.Status = DoctorFail
		c.Message = "no usable camp/fest/festival on PATH"
		return c
	}
}

// noMarketplacesMessage is reported as ok: a fresh install has no marketplace
// until a command needs one, and nothing is broken. doctor deliberately
// does not seed the official marketplace itself: seeding creates the installer
// home and performs a git clone, and doctor is a read-only health check that
// must not mkdir a home (internal/app/list_readonly_test.go pins that). browse
// and marketplace list are the seeding paths, so doctor points at one.
const noMarketplacesMessage = "no marketplace fetched yet; 'festival browse' fetches the official one"

// removedMarketplacesMessage covers a home whose marketplaces were removed. The
// official one is only ever seeded once, so browse will not bring it back.
const removedMarketplacesMessage = "no marketplaces registered; add one with 'festival marketplace add <url>'"

// officialSeedAttempted reports whether the one-time official seed already ran.
// It never creates the installer home.
func officialSeedAttempted(ctx context.Context) (bool, error) {
	home, err := state.Home(ctx)
	if err != nil {
		return false, err
	}
	db, ok, err := state.OpenDBIfExists(ctx, home)
	if err != nil || !ok {
		return false, err
	}
	defer func() { _ = db.Close(ctx) }()
	return state.SeedMarkerExists(ctx, db.Raw(), state.OfficialSeedKey)
}

func checkSourcesReachable(ctx context.Context) DoctorCheck {
	c := DoctorCheck{ID: "sources_reachable"}
	// This check is about reachability, not verification; checkMarketplaceTrust
	// below is the dedicated check that reads ListView.Verified.
	views, err := source.ListMarketplacesIfExists(ctx, source.DefaultVerifyOptions(nil, false))
	if err != nil {
		c.Status = DoctorFail
		c.Message = err.Error()
		return c
	}
	var broken []string
	for _, v := range views {
		if v.Err != "" {
			broken = append(broken, v.Name)
		}
	}
	switch {
	case len(views) == 0:
		seeded, err := officialSeedAttempted(ctx)
		if err != nil {
			c.Status = DoctorFail
			c.Message = err.Error()
			return c
		}
		if seeded {
			c.Status = DoctorWarn
			c.Message = removedMarketplacesMessage
			return c
		}
		c.Status = DoctorOK
		c.Message = noMarketplacesMessage
	case len(broken) > 0:
		c.Status = DoctorFail
		c.Message = "unreachable sources: " + strings.Join(broken, ", ")
	default:
		c.Status = DoctorOK
		c.Message = fmt.Sprintf("%d source(s) reachable", len(views))
	}
	return c
}

// checkMarketplaceTrust reports whether every registered source verifies
// against the pinned trust root, so a stale or missing signature is visible
// in one command instead of requiring someone to diff a manifest against its
// detached .sig by hand.
func checkMarketplaceTrust(ctx context.Context) DoctorCheck {
	// Doctor never installs; it only reports. AllowUnverified is true and the
	// warn writer is discarded so an unsigned source does not abort the check
	// or corrupt `doctor --json` output. This does not weaken verification: a
	// tampered document still fails with E_SIG_INVALID (surfaced via
	// ListView.Err), and ListView.Verified is still false for anything
	// unsigned. Policy is intentionally not set here: ListMarketplaces routes
	// every source through voFor, which overwrites Policy per source anyway
	// (internal/source/manager.go), so a value here would never take effect.
	vo := source.VerifyOptions{
		KeyStore:        verify.PinnedKeyStore(),
		AllowUnverified: true,
		WarnWriter:      io.Discard,
	}
	views, err := source.ListMarketplacesIfExists(ctx, vo)
	if err != nil {
		return DoctorCheck{ID: "marketplace_trust", Status: DoctorFail, Message: err.Error()}
	}
	return marketplaceTrustFrom(views)
}

// signatureErrorCodes are errpkg codes that mean a signature was present but
// could not be trusted: malformed, wrong algorithm, unknown key id, does not
// verify, or the .sig file itself could not be read. Distinct from an absent
// signature (ListView.Err == "", ListView.Verified == false), which is the
// benign, expected state for a third-party source with no key infrastructure.
var signatureErrorCodes = []string{
	"E_SIG_INVALID", "E_SIG_MALFORMED", "E_SIG_ALG", "E_SIG_CTX", "E_KEY_NOT_FOUND", "E_MARKETPLACE_SIG_READ",
}

func isSignatureError(errText string) bool {
	for _, code := range signatureErrorCodes {
		if strings.Contains(errText, code) {
			return true
		}
	}
	return false
}

// marketplaceTrustFrom is the pure decision logic behind checkMarketplaceTrust.
// It is unexported but tested directly (package app, doctor_internal_test.go)
// so it can be table-tested without a database or a filesystem. An unverified
// official source always fails, even alongside an unverified third party,
// because the official source is signed and unsigned content there means
// something is wrong. A third-party source with a present-but-invalid
// signature also fails, distinctly from one with no signature at all: a
// tampered document must not read the same as a normal, knowingly-unsigned
// add, or the message stops being actionable.
func marketplaceTrustFrom(views []source.ListView) DoctorCheck {
	c := DoctorCheck{ID: "marketplace_trust"}
	var officialUnverified, thirdPartyInvalid, thirdPartyUnsigned []string
	for _, v := range views {
		if v.Verified {
			continue
		}
		if v.Name == state.OfficialSeedKey {
			officialUnverified = append(officialUnverified, v.Name)
			continue
		}
		if isSignatureError(v.Err) {
			thirdPartyInvalid = append(thirdPartyInvalid, v.Name)
			continue
		}
		thirdPartyUnsigned = append(thirdPartyUnsigned, v.Name)
	}
	switch {
	case len(views) == 0:
		c.Status = DoctorOK
		c.Message = "no marketplaces to verify"
	case len(officialUnverified) > 0:
		c.Status = DoctorFail
		c.Message = "official marketplace metadata is not signed or does not verify: " +
			strings.Join(officialUnverified, ", ")
	case len(thirdPartyInvalid) > 0:
		c.Status = DoctorFail
		c.Message = "third-party source has a signature that does not verify: " +
			strings.Join(thirdPartyInvalid, ", ")
	case len(thirdPartyUnsigned) > 0:
		c.Status = DoctorWarn
		c.Message = "unsigned third-party sources: " + strings.Join(thirdPartyUnsigned, ", ")
	default:
		c.Status = DoctorOK
		c.Message = fmt.Sprintf("%d source(s) verified against the pinned key", len(views))
	}
	return c
}

func checkReceiptsIntegrity(ctx context.Context) DoctorCheck {
	c := DoctorCheck{ID: "receipts_integrity"}
	home, err := state.Home(ctx)
	if err != nil {
		c.Status = DoctorFail
		c.Message = err.Error()
		return c
	}
	db, ok, err := state.OpenDBIfExists(ctx, home)
	if err != nil {
		c.Status = DoctorFail
		c.Message = err.Error()
		return c
	}
	if !ok {
		c.Status = DoctorOK
		c.Message = "no receipts"
		return c
	}
	defer func() { _ = db.Close(ctx) }()

	recs, err := receipts.List(ctx, db.Raw(), receipts.Filter{})
	if err != nil {
		c.Status = DoctorFail
		c.Message = err.Error()
		return c
	}
	var problems []string
	for _, r := range recs {
		for _, f := range r.OwnedFiles {
			if f.Hash == "" {
				continue
			}
			if err := artifacts.VerifySHA256(ctx, f.Path, f.Hash); err != nil {
				problems = append(problems, r.PackageID+":"+f.Path)
			}
		}
	}
	switch {
	case len(recs) == 0:
		c.Status = DoctorOK
		c.Message = "no receipts"
	case len(problems) > 0:
		c.Status = DoctorFail
		c.Message = "orphan or mismatched receipt files: " + strings.Join(problems, ", ")
	default:
		c.Status = DoctorOK
		c.Message = fmt.Sprintf("%d receipt(s) verified", len(recs))
	}
	return c
}

func checkPathShadowing(ctx context.Context) DoctorCheck {
	c := DoctorCheck{ID: "path_shadowing", Status: DoctorOK, Message: "no managed binary is shadowed"}
	origin, _ := DetectSuite(ctx)
	if len(origin.Shadows) > 0 {
		var names []string
		for _, s := range origin.Shadows {
			names = append(names, s.Path)
		}
		c.Status = DoctorWarn
		c.Message = "PATH copies ahead of or beside the active prefix: " + strings.Join(names, ", ")
		return c
	}
	var shadowed []string
	for _, tool := range managedBinaries {
		res, err := ResolveWhich(ctx, tool)
		if err != nil {
			continue
		}
		if res.Shadowed {
			shadowed = append(shadowed, tool)
		}
	}
	if len(shadowed) > 0 {
		c.Status = DoctorWarn
		c.Message = "managed binaries shadowed on PATH: " + strings.Join(shadowed, ", ")
	}
	return c
}
