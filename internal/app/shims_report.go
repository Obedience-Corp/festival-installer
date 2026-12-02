package app

import (
	"fmt"
	"strings"
)

type providerReport struct {
	Shell      string
	ShellPath  string
	Profile    string
	Written    []string
	Evidence   map[string]shadowEvidence
	WouldFix   bool
	Unwritable []string
	Declined   string
	KeepOrder  bool
}

type shadowEvidence struct {
	File string
	Line int
	Dir  string
}

// providerChecksFor builds every provider_wrapper message in one place. A
// report carries file paths, line numbers and PATH directories, never the text
// of a person's startup line.
func providerChecksFor(rep providerReport, before, after map[string]providerState) []IntegrationCheck {
	var checks []IntegrationCheck
	for _, name := range providerNames {
		was, now := before[name], after[name]
		c := IntegrationCheck{ID: "provider_wrapper", Provider: name, Resolved: now.Resolved, Path: rep.ShellPath, OwnDefinition: now.Own}
		switch {
		case now.Status == providerShadowed && len(rep.Unwritable) > 0 && !rep.WouldFix:
			c.Status, c.Path, c.Shadow = providerShadowed, rep.Profile, now.Winner
			c.Message = fmt.Sprintf("%s resolves to %s, ahead of Festival's provider PATH line. Festival did not change %s. To start it under obey anyway: obey wrap %s. To turn provider wrapping off: `%s`.", name, shown(now.Resolved), strings.Join(rep.Unwritable, ", "), name, undoDisable)
		case now.Status == providerShadowed && rep.WouldFix:
			c.Status, c.Repairable, c.Path, c.Shadow = providerShadowed, true, rep.Profile, now.Winner
			c.Message = fmt.Sprintf("%s resolves to %s, ahead of Festival's provider PATH line. Repair will put that line at the end of %s so typed %s runs under obey.", name, shown(now.Resolved), rep.Profile, name)
		case now.Status == providerShadowed && rep.KeepOrder:
			c.Status, c.Shadow, c.Undo = providerShadowed, now.Winner, undoEnable
			c.Message = fmt.Sprintf("You asked Festival to keep your PATH order, so typed %s resolves to %s, not to Festival's shim. To let Festival keep its provider PATH line first again: `%s`. To turn provider wrapping off: `%s`.", name, shown(now.Resolved), undoEnable, undoDisable)
		case now.Status == providerShadowed && rep.Declined != "":
			c.Status, c.Path, c.Shadow, c.Undo = providerShadowed, rep.Declined, now.Winner, undoEnable
			c.Message = fmt.Sprintf("You removed Festival's provider PATH line from %s. To let Festival keep it first again: `%s`. To turn provider wrapping off: `%s`.", rep.Declined, undoEnable, undoDisable)
		case now.Status == providerShadowed:
			c.Status, c.Path, c.Shadow = providerShadowed, rep.Profile, now.Winner
			c.Message = fmt.Sprintf("%s still resolves to %s. Festival's provider PATH line is already at the end of %s, so something that runs after it (a login file, a file your startup sources, or a shell hook) puts %s first. To start it under obey anyway: obey wrap %s. To turn provider wrapping off: `%s`.", name, shown(now.Resolved), rep.Profile, shownDir(now.Winner), name, undoDisable)
		case was.Status == providerShadowed && len(rep.Written) > 0 && (now.Status == providerReady || now.Status == providerWrapped):
			c.Status, c.Path, c.Undo, c.Shadow = providerReordered, rep.Written[0], undoKeepPathOrder, was.Winner
			c.Message = fmt.Sprintf("Festival put its provider PATH line at the end of %s so typed %s runs under obey. %s put %s ahead of it. To undo: `%s`.", strings.Join(rep.Written, ", "), name, shadowCause(rep.Evidence[name]), shownDir(was.Winner), undoKeepPathOrder)
		default:
			c.Status = now.Status
			c.Message = baseMessage(rep.Shell, name, now)
		}
		checks = append(checks, c)
	}
	return checks
}

func shadowCause(ev shadowEvidence) string {
	if ev.Line > 0 {
		return fmt.Sprintf("Line %d of %s", ev.Line, ev.File)
	}
	return "A line the installer could not locate (a file your startup sources, or a shell hook)"
}

func shown(path string) string {
	if path == "" {
		return "nothing on PATH"
	}
	return path
}

func shownDir(dir string) string {
	if dir == "" {
		return "another directory"
	}
	return dir
}

func baseMessage(shell, name string, st providerState) string {
	switch st.Status {
	case providerWrapped:
		return fmt.Sprintf("Your own %s command in %s still runs, and the agent it starts is wrapped by obey.", name, shell)
	case providerAbsolute:
		return fmt.Sprintf("Your own %s command in %s runs %s directly, so Festival cannot wrap it. To start it under obey: obey wrap %s.", name, shell, st.Token, name)
	case providerUnclassified:
		if !st.Truncated {
			return fmt.Sprintf("Your own %s command in %s names %s, but not as a command Festival recognises, so Festival cannot tell whether it starts under obey. To start it under obey: obey wrap %s.", name, shell, name, name)
		}
		return fmt.Sprintf("Your own %s command in %s is longer than Festival reads (64 KiB), so Festival cannot tell whether it starts under obey. To start it under obey: obey wrap %s.", name, shell, name)
	case providerNotInstalled:
		return fmt.Sprintf("%s is not installed on this machine. Festival wraps it once it is.", name)
	}
	return fmt.Sprintf("%s starts under obey in %s.", name, shell)
}
