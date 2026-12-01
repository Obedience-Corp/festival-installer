// Package testenv keeps host test runs away from the person's real home.
package testenv

import (
	"fmt"
	"os"
	"path/filepath"
)

// Runner is the part of *testing.M that RunWithIsolatedHome needs.
type Runner interface{ Run() int }

// RunWithIsolatedHome runs a package's tests with HOME, USERPROFILE and the
// shell startup locations pointed at a fresh temp directory, so a test that
// reaches the shell integration writer can never edit the real ~/.zshrc. Go's
// own caches and module directory stay where they were, so tests that build
// binaries do not refill them. A test that sets HOME itself still wins.
func RunWithIsolatedHome(m Runner) int {
	pinGoDirs()
	dir, err := os.MkdirTemp("", "festival-test-home-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "testenv: isolated home: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	for key, value := range map[string]string{
		"HOME":            dir,
		"USERPROFILE":     dir,
		"XDG_CONFIG_HOME": filepath.Join(dir, ".config"),
	} {
		if err := os.Setenv(key, value); err != nil {
			fmt.Fprintf(os.Stderr, "testenv: set %s: %v\n", key, err)
			return 1
		}
	}
	if err := os.Unsetenv("ZDOTDIR"); err != nil {
		fmt.Fprintf(os.Stderr, "testenv: unset ZDOTDIR: %v\n", err)
		return 1
	}
	return m.Run()
}

// pinGoDirs records the go command's home-derived directories before HOME
// moves, leaving any value the caller already set untouched.
func pinGoDirs() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	gopath := os.Getenv("GOPATH")
	if gopath == "" {
		gopath = filepath.Join(home, "go")
		_ = os.Setenv("GOPATH", gopath)
	}
	if os.Getenv("GOMODCACHE") == "" {
		_ = os.Setenv("GOMODCACHE", filepath.Join(filepath.SplitList(gopath)[0], "pkg", "mod"))
	}
	if os.Getenv("GOCACHE") == "" {
		if cache, err := os.UserCacheDir(); err == nil {
			_ = os.Setenv("GOCACHE", filepath.Join(cache, "go-build"))
		}
	}
	if os.Getenv("GOENV") == "" {
		if config, err := os.UserConfigDir(); err == nil {
			_ = os.Setenv("GOENV", filepath.Join(config, "go", "env"))
		}
	}
}
