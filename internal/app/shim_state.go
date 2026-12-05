package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

const (
	shimStateName          = "shim-state.json"
	shimStateSchemaVersion = 1

	pendingReorderedKey  = "pending_reordered"
	codexHooksPendingKey = "codex_hooks_pending"
)

// shimState lives in its own file because released installers rewrite
// integrations.json from a three-field struct and would drop these keys.
// Keys it does not know are written back unchanged.
type shimState struct {
	SchemaVersion int
	Written       []string
	Declined      []string
	KeepPathOrder bool
	// UncheckedStart is the bash start ("-ic" or "-lic") the last run could
	// not finish; the next run probes it first.
	UncheckedStart string
	// PendingReordered lists startup files whose provider line Festival wrote
	// or moved and that the person has not yet been told about.
	PendingReordered []string
	// CodexHooksPending is set when setup rewrote Codex's hook entries and the
	// app has not yet told the person that Codex will ask for a review.
	CodexHooksPending bool
	extra             map[string]json.RawMessage
	blocked           string
}

func (s *shimState) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	known := map[string]any{"schema_version": &s.SchemaVersion, "written": &s.Written, "declined": &s.Declined, "keep_path_order": &s.KeepPathOrder, "bash_start_unchecked": &s.UncheckedStart, pendingReorderedKey: &s.PendingReordered, codexHooksPendingKey: &s.CodexHooksPending}
	for key, dst := range known {
		if value, ok := raw[key]; ok {
			if err := json.Unmarshal(value, dst); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
			delete(raw, key)
		}
	}
	s.extra = raw
	return nil
}

func (s shimState) MarshalJSON() ([]byte, error) {
	out := map[string]any{}
	for key, value := range s.extra {
		out[key] = value
	}
	out["schema_version"] = shimStateSchemaVersion
	if len(s.Written) > 0 {
		out["written"] = s.Written
	}
	if len(s.Declined) > 0 {
		out["declined"] = s.Declined
	}
	if s.KeepPathOrder {
		out["keep_path_order"] = true
	}
	if s.UncheckedStart != "" {
		out["bash_start_unchecked"] = s.UncheckedStart
	}
	if len(s.PendingReordered) > 0 {
		out[pendingReorderedKey] = s.PendingReordered
	}
	if s.CodexHooksPending {
		out[codexHooksPendingKey] = true
	}
	return json.Marshal(out)
}

func (s shimState) empty() bool {
	return len(s.Written) == 0 && len(s.Declined) == 0 && !s.KeepPathOrder && s.UncheckedStart == "" && len(s.PendingReordered) == 0 && !s.CodexHooksPending && len(s.extra) == 0
}

func readShimState(path string) (shellsetup.File, shimState, error) {
	f, err := shellsetup.Read(path)
	if err != nil {
		return f, shimState{}, fmt.Errorf("read provider shim state %s: %w", path, err)
	}
	var st shimState
	if f.Exists {
		if err := json.Unmarshal(f.Data, &st); err != nil {
			return f, shimState{}, fmt.Errorf("read provider shim state %s: %w", path, err)
		}
		if st.SchemaVersion != shimStateSchemaVersion {
			return f, shimState{}, fmt.Errorf("provider shim state %s has schema_version %d, this installer reads %d", path, st.SchemaVersion, shimStateSchemaVersion)
		}
	}
	return f, st, nil
}

func writeShimState(ctx context.Context, f shellsetup.File, st shimState, home string) error {
	if st.blocked != "" || !f.Exists && st.empty() {
		return nil
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	_, err = f.Write(ctx, append(data, '\n'), filepath.Join(home, "backups", "integration"))
	return err
}

func removeString(values []string, value string) []string {
	var out []string
	for _, v := range values {
		if v != value {
			out = append(out, v)
		}
	}
	return out
}

// dropPending forgets a file whose provider line is gone: there is nothing
// left to tell the person about. It never touches notified_reordered.
func (s *shimState) dropPending(path string) {
	s.PendingReordered = removeString(s.PendingReordered, path)
}

// notifiedReordered reads the told files kept in the keys this type passes
// through unchanged.
func (s shimState) notifiedReordered() ([]string, error) {
	raw, ok := s.extra[notifiedReorderedKey]
	if !ok {
		return nil, nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}
