package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

const (
	causeShimsUnsupported = "shims_unsupported"
	causeShellInit        = "shell_init"
	shimsDirName          = "shims"
	shimsSchemaVersion    = 1
	shimMarkerPrefix      = "# obey-wrap-shim"
)

var providerNames = shellsetup.ProviderNames

const (
	// shimPhaseBudget bounds the whole shim phase of an apply (ensure and every
	// probe start), so the first repair after an update stays short.
	shimPhaseBudget = 15 * time.Second
	// checkReserve keeps the end of the --check budget for the hook and
	// terminal-input checks that follow the shim phase.
	checkReserve = time.Second
)

// newShimPhase is a seam so a test can end the phase without waiting.
var newShimPhase = func(ctx context.Context, check bool) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok && check {
		return context.WithDeadline(ctx, deadline.Add(-checkReserve))
	}
	return context.WithTimeout(ctx, shimPhaseBudget)
}

type shimsOutcome int

const (
	shimsSupported shimsOutcome = iota
	shimsFailed
	shimsUnavailable
	shimsSchemaMismatch
)

type shimsRun struct {
	Outcome shimsOutcome
	Detail  string
	// StampStale: the shims are in place but obey changed after the last
	// ensure, so every launch runs the provider directly until ensure runs.
	StampStale bool
}

const stampStaleMessage = "obey changed after its provider shims were written, so a typed claude, codex or grok runs without obey until the next repair."

type shimPlan struct {
	Dir         string
	Active      bool
	Unavailable string
	// Unknown: the --check call to obey ran out of time, so whether this
	// obey writes shims, and so which helper text is right, is not known.
	Unknown bool
}

func (p shimPlan) activeDir() string {
	if p.Active {
		return p.Dir
	}
	return ""
}

func shimsDir(home string) string { return filepath.Join(home, shimsDirName) }

func runShims(ctx context.Context, obeyPath, verb, dir string) (shimsRun, error) {
	args := []string{"wrap", "shims", verb, "--dir", dir}
	if verb != "remove" {
		args = append(args, "--obey", obeyPath)
	}
	args = append(args, "--json")
	out, err := shellsetup.Run(ctx, obeyPath, args...)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return shimsRun{}, fmt.Errorf("obey wrap shims %s: %w", verb, err)
	}
	return classifyShimsRun(out, err), nil
}

func classifyShimsRun(out string, runErr error) shimsRun {
	var res struct {
		SchemaVersion int   `json:"schema_version"`
		OK            bool  `json:"ok"`
		StampCurrent  *bool `json:"stamp_current"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &res) != nil || res.SchemaVersion == 0 {
		return shimsRun{Outcome: shimsUnavailable, Detail: shortDetail(out, runErr)}
	}
	if res.SchemaVersion != shimsSchemaVersion {
		return shimsRun{Outcome: shimsSchemaMismatch, Detail: fmt.Sprintf("obey reported provider shim schema %d, this installer reads %d", res.SchemaVersion, shimsSchemaVersion)}
	}
	if runErr != nil || !res.OK {
		if res.StampCurrent != nil && !*res.StampCurrent {
			return shimsRun{Outcome: shimsFailed, Detail: stampStaleMessage, StampStale: true}
		}
		return shimsRun{Outcome: shimsFailed, Detail: shortDetail(out, runErr)}
	}
	return shimsRun{Outcome: shimsSupported}
}

func shortDetail(out string, err error) string {
	text := strings.TrimSpace(out)
	if text == "" && err != nil {
		text = err.Error()
	}
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[:i]
	}
	if len(text) > 200 {
		text = text[:200]
	}
	return text
}

func installerOwnsObey(ctx context.Context, path string) bool {
	if _, found, err := readReceipt(ctx, ObeyPackageID); err != nil || !found {
		return false
	}
	managed := managedToolPath(ctx, "obey")
	return managed != "" && samePath(path, managed)
}

func shimsUnavailableReason(run shimsRun) string {
	if run.Outcome == shimsSchemaMismatch {
		return run.Detail + ". Update the Festival installer, then repair setup"
	}
	return "This obey cannot write provider shims, so Festival keeps its shell functions. Update obey to start your own provider commands under obey"
}

func (r *IntegrationReport) planShims(ctx context.Context, home, obeyPath string, check bool) (shimPlan, bool) {
	dir := shimsDir(home)
	verb := "ensure"
	if check {
		verb = "check"
	}
	run, err := runShims(ctx, obeyPath, verb, dir)
	if err != nil {
		r.addTimedOut("shims", dir, timedOutMessage)
		if check {
			return shimPlan{Dir: dir, Active: true, Unknown: true}, true
		}
		return shimPlan{}, false
	}
	switch run.Outcome {
	case shimsSupported:
		message := "Provider shims are written."
		if check {
			message = "Provider shims are current."
		}
		r.add("shims", "ready", message, dir, false)
		return shimPlan{Dir: dir, Active: true}, true
	case shimsFailed:
		if check && run.StampStale {
			r.add("shims", "stale", "Provider shims are in place, but "+run.Detail, dir, true)
			return shimPlan{Dir: dir, Active: true}, true
		}
		if check {
			r.add("shims", "stale", "Provider shims need repair: "+run.Detail, dir, true)
			return shimPlan{Dir: dir, Active: true}, true
		}
		r.add("shims", "failed", "Provider shims could not be written: "+run.Detail, dir, true)
		return shimPlan{}, false
	}
	if run.Outcome == shimsUnavailable && installerOwnsObey(ctx, obeyPath) {
		r.add("obey", "upgrade_required", "Update obey: it cannot write provider shims yet. Until then Festival keeps its shell functions.", obeyPath, true)
		r.Checks[len(r.Checks)-1].Cause = causeShimsUnsupported
	}
	return shimPlan{Unavailable: shimsUnavailableReason(run)}, true
}

func (r *IntegrationReport) addProvider(c IntegrationCheck, lowersReady bool) {
	r.Checks = append(r.Checks, c)
	if lowersReady {
		r.Ready = false
	}
}

func (r *IntegrationReport) providerShimsUnavailable(shell, path, reason string, custom []string) {
	own := map[string]bool{}
	for _, name := range custom {
		own[name] = true
	}
	for _, name := range providerNames {
		message := fmt.Sprintf("%s. Festival keeps the shell function for %s in %s.", reason, name, shell)
		if own[name] {
			message = fmt.Sprintf("%s. Your own %s command in %s stays as it is and does not start under obey. To start it under obey now, run obey wrap %s.", reason, name, shell, name)
		}
		r.addProvider(IntegrationCheck{ID: "provider_wrapper", Status: "shims_unavailable", Message: message, Path: path, Provider: name}, false)
	}
}
