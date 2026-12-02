package app

import (
	"context"
	"errors"
	"runtime"
)

const (
	timedOutMessage = "Festival did not finish this check in time, so whether it is ready is not known. Nothing here is known to be broken; the next repair checks it again."
	notRunMessage   = "Festival ran out of time before it could run this check, so whether it is ready is not known. Nothing here is known to be broken; the next repair checks it again."
)

// endedByTime reports whether err, or the run's own context, ended because
// time ran out or the run was cancelled. Such an end says nothing about the
// thing being checked.
func endedByTime(ctx context.Context, err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || ctx != nil && ctx.Err() != nil
}

// addTimedOut is the one way a check that ran out of time is reported: status
// failed, repairable, timed_out, a plain message and no cause.
func (r *IntegrationReport) addTimedOut(id, path, message string) {
	r.Checks = append(r.Checks, IntegrationCheck{ID: id, Status: "failed", Message: message, Path: path, Repairable: true, TimedOut: true})
	r.Ready = false
}

func (r *IntegrationReport) hasCheck(id, path string) bool {
	for _, c := range r.Checks {
		if c.ID == id && (path == "" || c.Path == path) {
			return true
		}
	}
	return false
}

// fillNotRun keeps a check that could not start because time ran out in the
// report, as not run and timed out, instead of leaving it out.
func (r *IntegrationReport) fillNotRun(ctx context.Context, targets []integrationShellTarget, shells bool) {
	if ctx.Err() == nil {
		return
	}
	if shells {
		for _, t := range targets {
			if t.Unavailable == nil && t.Name != "" && !r.hasCheck("fresh_shell", t.Path) {
				r.addTimedOut("fresh_shell", t.Path, notRunMessage)
			}
		}
		if runtime.GOOS == "linux" && !r.hasCheck("terminal_input", "") {
			r.addTimedOut("terminal_input", "", notRunMessage)
		}
	}
	if !r.hasCheck("bridge", "") {
		r.addTimedOut("bridge", "", notRunMessage)
	}
}
