package app

import "testing"

func TestProviderWrapEligible(t *testing.T) {
	cases := []struct {
		goos, shell string
		want        bool
	}{
		{"linux", "bash", true},
		{"darwin", "zsh", true},
		{"linux", "fish", true},
		{"windows", "bash", false},
		{"linux", "pwsh", false},
		{"linux", "powershell", false},
		{"darwin", "nu", false},
	}
	for _, tc := range cases {
		if got := providerWrapEligible(tc.goos, tc.shell); got != tc.want {
			t.Errorf("%s/%s: got %v, want %v", tc.goos, tc.shell, got, tc.want)
		}
	}
}
