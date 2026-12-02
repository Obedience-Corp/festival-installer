package cli_test

import (
	"strings"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/cli"
)

func TestSetupIntegrationsFlags(t *testing.T) {
	setup := cli.NewSetupCommand()
	integrations, _, err := setup.Find([]string{"integrations"})
	if err != nil || integrations.Name() != "integrations" {
		t.Fatalf("integrations subcommand: %v", err)
	}
	flag := integrations.Flags().Lookup("keep-path-order")
	if flag == nil || flag.DefValue != "false" {
		t.Fatalf("keep-path-order flag: %+v", flag)
	}
	setup.SetArgs([]string{"integrations", "--check", "--keep-path-order", "--json"})
	setup.SilenceErrors, setup.SilenceUsage = true, true
	var out strings.Builder
	setup.SetOut(&out)
	setup.SetErr(&out)
	if err := setup.Execute(); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("--check --keep-path-order: %v", err)
	}
}
