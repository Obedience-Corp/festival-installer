//go:build !notty && !container_fs && !app_native

package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRealHomeIsNotReachable(t *testing.T) {
	for _, key := range []string{"HOME", "USERPROFILE"} {
		if value := os.Getenv(key); !strings.HasPrefix(filepath.Base(value), "festival-test-home-") {
			t.Fatalf("%s=%q is not the isolated test home: the package TestMain (testenv.RunWithIsolatedHome) did not run", key, value)
		}
	}
	if !strings.HasPrefix(os.Getenv("XDG_CONFIG_HOME"), os.Getenv("HOME")) {
		t.Fatalf("XDG_CONFIG_HOME=%q is outside HOME", os.Getenv("XDG_CONFIG_HOME"))
	}
	if os.Getenv("ZDOTDIR") != "" {
		t.Fatalf("ZDOTDIR=%q is set", os.Getenv("ZDOTDIR"))
	}
}
