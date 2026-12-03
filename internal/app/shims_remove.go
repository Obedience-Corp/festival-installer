package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/Obedience-Corp/festival-installer/internal/shellsetup"
)

// providerWrapEligible is where obey wrap, and so the shims, can run: not on
// Windows, and only in bash, zsh and fish.
func providerWrapEligible(goos, shell string) bool {
	return goos != "windows" && (shell == "bash" || shell == "zsh" || shell == "fish")
}

// removeShimBlocks cuts the shim block from the given profiles and from every
// profile the state says the installer wrote one into. A damaged marker pair
// is the person's edit: the file is left untouched and reported.
func (r *IntegrationReport) removeShimBlocks(ctx context.Context, st *shimState, paths []string, home string, check bool) {
	if ctx.Err() != nil {
		return
	}
	all := append(append([]string(nil), paths...), st.Written...)
	seen := map[string]bool{}
	for _, path := range all {
		if seen[path] {
			continue
		}
		seen[path] = true
		f, err := shellsetup.Read(path)
		if err != nil {
			r.add("profile", "failed", err.Error(), path, true)
			continue
		}
		next, err := shellsetup.MergeShim(string(f.Data), isFishProfile(path), "")
		if err != nil {
			r.addProvider(IntegrationCheck{ID: "profile", Status: "unmatched", Message: err.Error() + " in this startup file, so Festival left it untouched.", Path: path}, false)
			st.Written = removeString(st.Written, path)
			continue
		}
		if next == string(f.Data) {
			st.Written = removeString(st.Written, path)
			st.dropPending(path)
			continue
		}
		if check {
			r.add("profile", "stale", "Festival's provider PATH line is still in this startup file.", path, true)
			continue
		}
		if _, err := f.Write(ctx, []byte(next), filepath.Join(home, "backups", "integration")); err != nil {
			r.add("profile", "failed", err.Error(), path, true)
			continue
		}
		r.Changed = true
		st.Written = removeString(st.Written, path)
		st.dropPending(path)
	}
}

func obeyPathForShimRemoval(ctx context.Context) string {
	if p := managedToolPath(ctx, "obey"); p != "" {
		return p
	}
	if p, err := exec.LookPath("obey"); err == nil {
		return p
	}
	return ""
}

func shimFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && hasShimMarker(path) {
			out = append(out, path)
		}
	}
	return out
}

// shimStampName is the file obey's ensure writes beside the shims; a shim
// wraps only while obey is not newer than it.
const shimStampName = ".obey-wrap-stamp"

// sweepShimDir deletes only regular files that are shims by their first two
// lines and obey's stamp, then the directory when nothing else is left in it.
func sweepShimDir(dir string) (kept bool, err error) {
	files := shimFiles(dir)
	stamp := filepath.Join(dir, shimStampName)
	if info, err := os.Lstat(stamp); err == nil && info.Mode().IsRegular() {
		files = append(files, stamp)
	}
	for _, path := range files {
		if err := os.Remove(path); err != nil {
			return true, err
		}
	}
	left, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	if len(left) > 0 {
		return true, nil
	}
	if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return true, err
	}
	return false, nil
}

func (r *IntegrationReport) removeShimDir(ctx context.Context, home, obeyPath string, check bool) {
	dir := shimsDir(home)
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) || ctx.Err() != nil {
		return
	}
	shims := shimFiles(dir)
	if check {
		if len(shims) > 0 {
			r.add("shims", "stale", "Provider shims are still present.", dir, true)
		}
		return
	}
	if obeyPath != "" && len(shims) > 0 {
		if _, err := runShims(ctx, obeyPath, "remove", dir); err != nil {
			r.addTimedOut("shims", dir, timedOutMessage)
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	kept, err := sweepShimDir(dir)
	if err != nil {
		r.add("shims", "failed", "Provider shims could not be removed: "+err.Error(), dir, true)
		return
	}
	if len(shims) == 0 && kept {
		return
	}
	message := "Provider shims were removed."
	if kept {
		message = fmt.Sprintf("Provider shims were removed. %s was kept because it holds files Festival did not write.", dir)
	}
	r.Changed = true
	r.addProvider(IntegrationCheck{ID: "shims", Status: "removed", Message: message, Path: dir}, false)
}
