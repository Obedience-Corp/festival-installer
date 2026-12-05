//go:build container_fs

package app

import (
	"encoding/json"
	"os"
	"testing"
)

// requireNoShimState fails when the shim state file holds anything beyond the
// pending Codex flag, which a first repair writes whether or not a shim block
// exists. These tests are about shim-block state.
func requireNoShimState(t *testing.T, path, msg string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for key := range doc {
		if key != "schema_version" && key != codexHooksPendingKey {
			t.Fatalf("%s: %s", msg, data)
		}
	}
}
