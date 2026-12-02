package shellsetup

import "fmt"

// ShimBlock is the startup block that keeps the provider shim directory first
// on PATH in interactive shells. It is self-contained: the helper's prepend
// function is unset before profile lines after the main block run. Fish sets
// PATH directly: fish_add_path would rebuild PATH from fish_user_paths and move
// the helper's tool directories ahead of a person's own later PATH line too.
// Entries are compared with test, not string match, which would glob.
func ShimBlock(shell, dir string) string {
	return Marked(ShimBegin, ShimEnd, shimPathLine(shell, dir))
}

func shimPathLine(shell, dir string) string {
	q := Quote(shell, dir)
	if shell == "fish" {
		return fmt.Sprintf("if status is-interactive\n  set -l __festival_path %s\n  for __festival_entry in $PATH\n    test \"$__festival_entry\" = %s; or set -a __festival_path $__festival_entry\n  end\n  set -gx PATH $__festival_path\nend\n", q, q)
	}
	return fmt.Sprintf("case $- in *i*) case \":$PATH:\" in \":\"%s\":\"*) ;; *) PATH=%s:$PATH; export PATH ;; esac ;; esac\n", q, q)
}
