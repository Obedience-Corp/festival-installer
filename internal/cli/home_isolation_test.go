//go:build !notty && !container_fs && !app_native

package cli_test

import (
	"os"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/testenv"
)

// TestMain keeps every test in this package off the person's real home, so
// shell integration writes land in a temp directory.
func TestMain(m *testing.M) {
	os.Exit(testenv.RunWithIsolatedHome(m))
}
