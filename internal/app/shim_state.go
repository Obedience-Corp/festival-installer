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
	extra          map[string]json.RawMessage
	blocked        string
}

func (s *shimState) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	known := map[string]any{"schema_version": &s.SchemaVersion, "written": &s.Written, "declined": &s.Declined, "keep_path_order": &s.KeepPathOrder, "bash_start_unchecked": &s.UncheckedStart}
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
	return json.Marshal(out)
}

func (s shimState) empty() bool {
	return len(s.Written) == 0 && len(s.Declined) == 0 && !s.KeepPathOrder && s.UncheckedStart == "" && len(s.extra) == 0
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
