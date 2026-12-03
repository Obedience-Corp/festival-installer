package app

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	errpkg "github.com/Obedience-Corp/festival-installer/internal/errors"
	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
	"github.com/Obedience-Corp/festival-installer/internal/state"
	"github.com/Obedience-Corp/festival-installer/internal/state/lock"
)

const (
	wrapNoticeSchemaKey   = "schema_version"
	notifiedWrappedKey    = "notified_wrapped"
	notifiedReorderedKey  = "notified_reordered"
	wrapNoticeLockTimeout = 15 * time.Second
	wrapNoticeMaxPath     = 4096
	wrapNoticeMaxText     = 1200
	wrapNoticeShownPath   = 120
	wrapNoticeFilesBudget = 400
)

var wrapNoticeProviders = []string{"claude", "codex", "grok"}

var wrapNoticeBeforeLock = func() {}

type WrapNoticeRequest struct {
	Providers []string
	Files     []string
}

type WrapNoticeAck struct {
	Acknowledged []string `json:"acknowledged"`
	Reordered    []string `json:"reordered"`
	Disabled     bool     `json:"disabled"`
	Notice       string   `json:"notice,omitempty"`
}

func verifiedWrapCheck(c IntegrationCheck) bool {
	return c.ID == "provider_wrapper" && !c.TimedOut
}

func wrappedProviders(checks []IntegrationCheck) []string {
	seen := map[string]bool{}
	for _, c := range checks {
		if verifiedWrapCheck(c) && (c.Status == "wrapped_custom" || c.Status == "reordered" && c.OwnDefinition) && slices.Contains(wrapNoticeProviders, c.Provider) {
			seen[c.Provider] = true
		}
	}
	var out []string
	for _, p := range wrapNoticeProviders {
		if seen[p] {
			out = append(out, p)
		}
	}
	return out
}

// unverifiedProviderStatus is a provider_wrapper status that stops a moved
// file from being listed: shadowed means something runs ahead of Festival's
// line again, failed means the check did not finish. The others (absolute_path,
// unclassified, not_installed, shims_unavailable) say nothing about line order.
func unverifiedProviderStatus(status string) bool {
	return status == providerShadowed || status == "failed"
}

// recordPendingReorder keeps a file Festival just wrote in the shim state as
// pending, unless the person was already told about it. A file the state
// cannot hold means the repair cannot promise the notice.
func (r *IntegrationReport) recordPendingReorder(st *shimState, path string) {
	told, err := st.notifiedReordered()
	if err != nil || !validWrapNoticeFile(path) {
		r.reorderUnrecorded = true
		return
	}
	if slices.Contains(told, path) {
		return
	}
	st.PendingReordered = addUnique(st.PendingReordered, path)
}

// holdsShimLine tells whether a startup file still holds Festival's provider
// line. A release without pending_reordered can remove or rewrite it.
var holdsShimLine = shimLineOnDisk

func shimLineOnDisk(path string) bool {
	f, err := shellsetup.Read(path)
	if err != nil || !f.Exists {
		return false
	}
	present, _, err := shellsetup.ShimAtEnd(string(f.Data), isFishProfile(path))
	return err == nil && present
}

// dropStalePending forgets pending files that no longer hold the line, so a
// writing repair never tells about a line that is gone.
func (s *shimState) dropStalePending() {
	for _, path := range slices.Clone(s.PendingReordered) {
		if !holdsShimLine(path) {
			s.dropPending(path)
		}
	}
}

// listableReordered keeps the pending files whose shell this report verified.
func (r *IntegrationReport) listableReordered(pending []string) []string {
	var out []string
	for _, path := range pending {
		if !validWrapNoticeFile(path) || !holdsShimLine(path) {
			continue
		}
		for _, sp := range r.verifiedProfiles {
			if sp.Verified && slices.Contains(sp.Profiles, path) {
				out = append(out, path)
				break
			}
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func newlyWrapped(checks []IntegrationCheck, told []string) []string {
	return without(wrappedProviders(checks), told)
}

func without(values, have []string) []string {
	var out []string
	for _, v := range values {
		if !slices.Contains(have, v) {
			out = append(out, v)
		}
	}
	return out
}

func intersect(values, have []string) []string {
	var out []string
	for _, v := range values {
		if slices.Contains(have, v) {
			out = append(out, v)
		}
	}
	return out
}

func sortedKeys(set map[string]bool) []string {
	var out []string
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func validWrapNoticeFile(path string) bool {
	if path == "" || len(path) > wrapNoticeMaxPath || !filepath.IsAbs(path) {
		return false
	}
	return !strings.ContainsFunc(path, func(r rune) bool { return unicode.IsControl(r) || r == '`' })
}

func normalizeWrapProviders(names []string) ([]string, error) {
	seen := map[string]bool{}
	for _, name := range names {
		if !slices.Contains(wrapNoticeProviders, name) {
			return nil, errpkg.New("E_WRAP_NOTICE_PROVIDER", fmt.Sprintf("unknown provider %q (expected claude, codex or grok)", name))
		}
		seen[name] = true
	}
	var out []string
	for _, p := range wrapNoticeProviders {
		if seen[p] {
			out = append(out, p)
		}
	}
	return out, nil
}

func normalizeWrapFiles(paths []string) ([]string, error) {
	seen := map[string]bool{}
	for _, path := range paths {
		if !validWrapNoticeFile(path) {
			return nil, errpkg.New("E_WRAP_NOTICE_FILE", fmt.Sprintf("%q is not an absolute profile path", path))
		}
		seen[path] = true
	}
	return sortedKeys(seen), nil
}

type wrapNoticeFile struct {
	file      shellsetup.File
	doc       map[string]json.RawMessage
	wrapped   []string
	reordered []string
	pending   []string
}

func readWrapNoticeFile(home string) (wrapNoticeFile, error) {
	s := wrapNoticeFile{doc: map[string]json.RawMessage{}}
	file, err := shellsetup.Read(filepath.Join(home, shimStateName))
	if err != nil {
		return s, errpkg.Wrap("E_WRAP_NOTICE_STATE", err, "read "+shimStateName)
	}
	s.file = file
	if !file.Exists {
		return s, nil
	}
	if _, typed, err := readShimState(filepath.Join(home, shimStateName)); err != nil {
		return s, errpkg.New("E_WRAP_NOTICE_STATE", err.Error())
	} else {
		s.pending = typed.PendingReordered
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(file.Data, &doc); err != nil || doc == nil {
		return s, errpkg.New("E_WRAP_NOTICE_STATE", shimStateName+" is not a JSON object")
	}
	s.doc = doc
	var version int
	if raw, ok := doc[wrapNoticeSchemaKey]; !ok || json.Unmarshal(raw, &version) != nil || version != shimStateSchemaVersion {
		return s, errpkg.New("E_WRAP_NOTICE_STATE", shimStateName+" has no schema_version this installer reads")
	}
	for key, dst := range map[string]*[]string{notifiedWrappedKey: &s.wrapped, notifiedReorderedKey: &s.reordered} {
		if raw, ok := doc[key]; ok {
			if err := json.Unmarshal(raw, dst); err != nil {
				return s, errpkg.New("E_WRAP_NOTICE_STATE", shimStateName+": "+key+" is not a list of strings")
			}
		}
	}
	return s, nil
}

func (s wrapNoticeFile) write(ctx context.Context, wrapped, reordered, pending []string) error {
	doc := maps.Clone(s.doc)
	if _, ok := doc[wrapNoticeSchemaKey]; !ok {
		doc[wrapNoticeSchemaKey] = json.RawMessage(strconv.Itoa(shimStateSchemaVersion))
	}
	for key, values := range map[string][]string{notifiedWrappedKey: wrapped, notifiedReorderedKey: reordered, pendingReorderedKey: pending} {
		if len(values) == 0 {
			delete(doc, key)
			continue
		}
		raw, err := json.Marshal(values)
		if err != nil {
			return errpkg.Wrap("E_WRAP_NOTICE_STATE", err, "encode "+key)
		}
		doc[key] = raw
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return errpkg.Wrap("E_WRAP_NOTICE_STATE", err, "encode "+shimStateName)
	}
	if _, err := s.file.Write(ctx, append(data, '\n'), ""); err != nil {
		return errpkg.Wrap("E_WRAP_NOTICE_STATE", err, "write "+shimStateName)
	}
	return nil
}

func (r *IntegrationReport) attachWrapNotice(home string, disabled bool) {
	if disabled {
		return
	}
	st, err := readWrapNoticeFile(home)
	if err != nil {
		r.ReorderOnly = false
		return
	}
	r.NewlyWrapped = newlyWrapped(r.Checks, st.wrapped)
	r.NewlyReordered = without(r.listableReordered(st.pending), st.reordered)
	// Silence only when every file this run wrote is already told or is told
	// by this very report; otherwise today's generic notice shows now.
	for _, path := range r.movedFiles {
		if !slices.Contains(st.reordered, path) && !slices.Contains(r.NewlyReordered, path) {
			r.ReorderOnly = false
			break
		}
	}
}

func AcknowledgeWrapNotice(ctx context.Context, req WrapNoticeRequest) (WrapNoticeAck, error) {
	ack := WrapNoticeAck{Acknowledged: []string{}, Reordered: []string{}}
	if err := ctx.Err(); err != nil {
		return ack, err
	}
	if os.Geteuid() == 0 {
		return ack, errpkg.New("E_WRAP_NOTICE_ROOT", "Run festival setup wrap-notice as your normal user, without sudo.")
	}
	providers, err := normalizeWrapProviders(req.Providers)
	if err != nil {
		return ack, err
	}
	files, err := normalizeWrapFiles(req.Files)
	if err != nil {
		return ack, err
	}
	if len(providers)+len(files) == 0 {
		return ack, errpkg.New("E_WRAP_NOTICE_EMPTY", "name at least one --provider or --file")
	}
	home, err := state.Home(ctx)
	if err != nil {
		return ack, err
	}
	integrationMu.Lock()
	defer integrationMu.Unlock()
	l, err := lock.NewFileLock(home)
	if err != nil {
		return ack, err
	}
	wrapNoticeBeforeLock()
	release, err := l.Acquire(ctx, wrapNoticeLockTimeout)
	if err != nil {
		return ack, err
	}
	defer func() { _ = release() }()
	settingsFile, err := shellsetup.Read(filepath.Join(home, "integrations.json"))
	if err != nil {
		return ack, err
	}
	var settings integrationSettings
	if settingsFile.Exists {
		if err := json.Unmarshal(settingsFile.Data, &settings); err != nil {
			return ack, fmt.Errorf("read integration preferences: %w", err)
		}
	}
	if settings.Disabled {
		ack.Disabled = true
		return ack, nil
	}
	st, err := readWrapNoticeFile(home)
	if err != nil {
		return ack, err
	}
	newProviders := without(providers, st.wrapped)
	newFiles := without(intersect(files, st.pending), st.reordered)
	if len(newProviders)+len(newFiles) == 0 {
		return ack, nil
	}
	if err := st.write(ctx, append(slices.Clone(st.wrapped), newProviders...), append(slices.Clone(st.reordered), newFiles...), without(st.pending, files)); err != nil {
		return ack, err
	}
	ack.Acknowledged = append(ack.Acknowledged[:0], newProviders...)
	ack.Reordered = append(ack.Reordered[:0], newFiles...)
	ack.Notice = WrapNoticeText(newProviders, newFiles)
	return ack, nil
}

func WrapNoticeText(providers, files []string) string {
	var lines []string
	if len(files) > 0 {
		lines = append(lines, fmt.Sprintf("Festival moved its line in %s so your provider commands start through obey first.", joinNames(backticked(fitFiles(files)))))
	}
	switch n := len(providers); {
	case n == 1:
		lines = append(lines, fmt.Sprintf("`%[1]s` now starts through obey so it can be sent to from the app. Your own `%[1]s` function or alias still runs.", providers[0]))
	case n > 1:
		lines = append(lines, fmt.Sprintf("%s now start through obey so they can be sent to from the app. Your own functions and aliases still run.", joinNames(backticked(providers))))
	}
	off := fmt.Sprintf("To turn this off: Settings > System > Terminal integration, or `%s`.", undoDisable)
	if len(files) > 0 {
		off = fmt.Sprintf("To undo only the moved line: `%s`. To turn wrapping off: Settings > System > Terminal integration, or `%s`.", undoKeepPathOrder, undoDisable)
	}
	lines = append(lines, off)
	return strings.Join(lines, "\n")
}

func fitFiles(files []string) []string {
	var shown []string
	used := 0
	for i, f := range files {
		if r := []rune(f); len(r) > wrapNoticeShownPath {
			f = "..." + string(r[len(r)-wrapNoticeShownPath:])
		}
		if i > 0 && used+len(f) > wrapNoticeFilesBudget {
			return append(shown, fmt.Sprintf("%d more files", len(files)-i))
		}
		shown = append(shown, f)
		used += len(f) + 4
	}
	return shown
}

func backticked(values []string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		if strings.HasSuffix(v, " more files") {
			out[i] = v
			continue
		}
		out[i] = "`" + v + "`"
	}
	return out
}
