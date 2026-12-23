//go:build !windows

package app

func scoopOwns(string) bool { return false }

func scoopOwnsApp(_, _ string) bool { return false }
