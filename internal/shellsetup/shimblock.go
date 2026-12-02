package shellsetup

import "fmt"

// ShimBlock is the startup block that keeps the provider shim directory first
// on PATH in interactive shells. It is self-contained: the helper's prepend
// function is unset before profile lines after the main block run. Fish sets
// PATH directly: fish_add_path would rebuild PATH from fish_user_paths and move
// the helper's tool directories ahead of a person's own later PATH line too.
func ShimBlock(shell, dir string) string {
	return Marked(ShimBegin, ShimEnd, shimPathLine(shell, dir))
}

func shimPathLine(shell, dir string) string {
	q := Quote(shell, dir)
	if shell == "fish" {
		return fmt.Sprintf("if status is-interactive\n  set -gx PATH %s (string match -v -- %s $PATH)\nend\n", q, q)
	}
	return fmt.Sprintf("case $- in *i*) case \":$PATH:\" in \":\"%s\":\"*) ;; *) PATH=%s:$PATH; export PATH ;; esac ;; esac\n", q, q)
}
