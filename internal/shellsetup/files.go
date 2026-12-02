// Package shellsetup manages the installer-owned part of shell startup files.
package shellsetup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const Begin = "# >>> festival shell integration >>>"
const End = "# <<< festival shell integration <<<"

const ShimBegin = "# >>> festival provider shims >>>"
const ShimEnd = "# <<< festival provider shims <<<"

func findMarked(original, begin, end string, heredocs bool) (int, int, error) {
	start, stop, offset := -1, -1, 0
	lines := strings.SplitAfter(original, "\n")
	inHeredoc := make([]bool, len(lines))
	if heredocs {
		inHeredoc = heredocLines(lines)
	}
	for i, line := range lines {
		if marker := strings.TrimSpace(line); inHeredoc[i] && (marker == begin || marker == end) {
			return -1, -1, fmt.Errorf("a marker line for the %q block is inside a here-document or a quoted string", begin)
		}
		switch strings.TrimSpace(line) {
		case begin:
			if start >= 0 || stop >= 0 {
				return -1, -1, fmt.Errorf("duplicate or out-of-order markers for the %q block", begin)
			}
			start = offset
		case end:
			if start < 0 || stop >= 0 {
				return -1, -1, fmt.Errorf("unmatched end marker for the %q block", begin)
			}
			stop = offset + len(line)
		}
		offset += len(line)
	}
	if start >= 0 && stop < 0 {
		return -1, -1, fmt.Errorf("unmatched begin marker for the %q block", begin)
	}
	return start, stop, nil
}

// MarkedSpan returns the byte range of the marked block, or -1, -1 when it is absent.
func MarkedSpan(original, begin, end string) (int, int, error) {
	return findMarked(original, begin, end, false)
}

// Merge preserves every byte outside the single owned block. An incomplete or
// duplicate marker is a conflict, not permission to rewrite a user's profile.
// An empty block removes the owned section.
func Merge(original, block string) (string, error) {
	return MergeMarked(original, Begin, End, block)
}

// MergeMarked is Merge for the block between begin and end.
func MergeMarked(original, begin, end, block string) (string, error) {
	return mergeMarked(original, begin, end, block, false)
}

func mergeMarked(original, begin, end, block string, heredocs bool) (string, error) {
	start, stop, err := findMarked(original, begin, end, heredocs)
	if err != nil {
		return "", err
	}
	if start >= 0 {
		return original[:start] + block + original[stop:], nil
	}
	if block == "" {
		return original, nil
	}
	if original != "" && !strings.HasSuffix(original, "\n") {
		original += "\n"
	}
	return original + block, nil
}

// MarkedAtEnd reports whether the marked block exists and only whitespace follows it.
func MarkedAtEnd(original, begin, end string) (present, atEnd bool, err error) {
	return markedAtEnd(original, begin, end, false)
}

func markedAtEnd(original, begin, end string, heredocs bool) (present, atEnd bool, err error) {
	start, stop, err := findMarked(original, begin, end, heredocs)
	if err != nil || start < 0 {
		return false, false, err
	}
	return true, strings.TrimSpace(original[stop:]) == "", nil
}

// EnsureMarkedAtEnd leaves the marked block as the last lines of the file,
// moving it there when other lines follow it. Every other byte is kept.
func EnsureMarkedAtEnd(original, begin, end, block string) (string, error) {
	return ensureMarkedAtEnd(original, begin, end, block, false)
}

func ensureMarkedAtEnd(original, begin, end, block string, heredocs bool) (string, error) {
	present, atEnd, err := markedAtEnd(original, begin, end, heredocs)
	if err != nil {
		return "", err
	}
	if present && !atEnd {
		original, err = mergeMarked(original, begin, end, "", heredocs)
		if err != nil {
			return "", err
		}
	}
	return mergeMarked(original, begin, end, block, heredocs)
}

// The shim-block forms refuse shim marker lines that sit inside a POSIX
// here-document, which a move or removal would otherwise cut. Fish has no
// here-documents, so its startup file is not scanned. The main block keeps
// the plain forms, as before.

func MergeShim(original string, fish bool, block string) (string, error) {
	return mergeMarked(original, ShimBegin, ShimEnd, block, !fish)
}

func ShimAtEnd(original string, fish bool) (present, atEnd bool, err error) {
	return markedAtEnd(original, ShimBegin, ShimEnd, !fish)
}

func EnsureShimAtEnd(original string, fish bool, block string) (string, error) {
	return ensureMarkedAtEnd(original, ShimBegin, ShimEnd, block, !fish)
}

// Marked wraps snippet in the begin and end markers.
func Marked(begin, end, snippet string) string {
	return begin + "\n# Managed by Festival setup.\n" + strings.TrimRight(snippet, "\n") + "\n" + end + "\n"
}

func Block(snippet string) string { return Marked(Begin, End, snippet) }

// File is a snapshot used for an optimistic write under the setup lock. RC
// symlinks remain symlinks: replacement targets their resolved regular file.
type File struct {
	Path   string
	Target string
	Data   []byte
	Mode   os.FileMode
	Exists bool
}

func Read(path string) (File, error) {
	f := File{Path: path, Target: path, Mode: 0o600}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		f.Target, err = filepath.EvalSymlinks(path)
		if err != nil {
			return f, fmt.Errorf("resolve profile symlink: %w", err)
		}
		info, err = os.Stat(f.Target)
		if err != nil {
			return f, err
		}
	}
	if !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return f, fmt.Errorf("profile must be a regular file no larger than 4 MiB: %s", path)
	}
	f.Mode, f.Exists = info.Mode().Perm(), true
	f.Data, err = os.ReadFile(f.Target)
	return f, err
}

// Write makes a content-addressed backup before replacing changed existing
// content. Equal content is never rewritten. Callers serialize setup writers.
func (f File) Write(ctx context.Context, data []byte, backupDir string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if f.Exists && bytes.Equal(f.Data, data) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(f.Target), 0o700); err != nil {
		return false, err
	}
	if f.Exists && backupDir != "" {
		if err := os.MkdirAll(backupDir, 0o700); err != nil {
			return false, err
		}
		name := fmt.Sprintf("%x-%x", sha256.Sum256([]byte(f.Target)), sha256.Sum256(f.Data))
		// Publish the backup atomically, and compare its bytes on every retry.
		// A previous interrupted write must never count as a completed backup.
		backup, err := Read(filepath.Join(backupDir, name))
		if err != nil {
			return false, err
		}
		if _, err := backup.Write(ctx, f.Data, ""); err != nil {
			return false, err
		}

	}
	file, err := os.CreateTemp(filepath.Dir(f.Target), ".festival-setup-*")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	if err = file.Chmod(f.Mode); err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return false, err
	}
	if closeErr != nil {
		return false, closeErr
	}
	current, err := Read(f.Path)
	if err != nil {
		return false, err
	}
	if current.Target != f.Target || current.Exists != f.Exists || !bytes.Equal(current.Data, f.Data) || current.Mode != f.Mode {
		return false, fmt.Errorf("profile changed during setup; retry: %s", f.Path)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := os.Rename(file.Name(), f.Target); err != nil {
		return false, err
	}
	return true, nil
}

type heredocEnd struct {
	word  string
	strip bool
}

// heredocLines marks the lines that are text rather than commands: the body
// lines of POSIX here-documents and lines that start inside a quoted string
// left open on an earlier line. A marker line there is never taken for
// Festival's block. As in bash and zsh, a delimiter line ending in a carriage
// return does not close its here-document.
func heredocLines(lines []string) []bool {
	inside := make([]bool, len(lines))
	var pending []heredocEnd
	quote := byte(0)
	for i, line := range lines {
		if len(pending) > 0 && quote == 0 {
			inside[i] = true
			text := strings.TrimSuffix(line, "\n")
			if pending[0].strip {
				text = strings.TrimLeft(text, "\t")
			}
			if text == pending[0].word {
				pending = pending[1:]
			}
			continue
		}
		inside[i] = quote != 0
		var openers []heredocEnd
		openers, quote = heredocOpeners(line, quote)
		pending = append(pending, openers...)
	}
	return inside
}

// heredocOpeners finds unquoted, uncommented << operators (not <<<) and their
// delimiter words in one line that starts in the given quote state, and
// returns the quote state the line ends in: ' and " strings, $'...' and
// backslash escapes carry across lines as they do in the shell.
func heredocOpeners(line string, quote byte) ([]heredocEnd, byte) {
	var out []heredocEnd
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			}
		case quote == '"' || quote == '$':
			if c == '\\' {
				i++
			} else if quote == '"' && c == '"' || quote == '$' && c == '\'' {
				quote = 0
			}
		case c == '\\':
			i++
		case c == '$' && strings.HasPrefix(line[i:], "$'"):
			quote = '$'
			i++
		case c == '\'' || c == '"':
			quote = c
		case c == '#' && (i == 0 || strings.IndexByte(" \t;&|()<>", line[i-1]) >= 0):
			return out, quote
		case strings.HasPrefix(line[i:], "<<<"):
			i += 2
		case strings.HasPrefix(line[i:], "$((") || strings.HasPrefix(line[i:], "(("):
			i = skipPast(line, i, "))")
		case strings.HasPrefix(line[i:], "$["):
			i = skipPast(line, i, "]")
		case c == '<' && strings.HasPrefix(line[i:], "<<"):
			end, next := heredocWord(line[i+2:])
			if end.word != "" {
				out = append(out, end)
			}
			i += 1 + next
		}
	}
	return out, quote
}

func heredocWord(rest string) (heredocEnd, int) {
	used := 0
	var end heredocEnd
	if strings.HasPrefix(rest, "-") {
		end.strip = true
		rest, used = rest[1:], 1
	}
	trimmed := strings.TrimLeft(rest, " \t")
	used += len(rest) - len(trimmed)
	var word strings.Builder
	quote := byte(0)
	i := 0
	for ; i < len(trimmed); i++ {
		c := trimmed[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				word.WriteByte(c)
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == '\\' {
			continue
		}
		if strings.IndexByte(" \t\r\n;&|<>()", c) >= 0 {
			break
		}
		word.WriteByte(c)
	}
	end.word = word.String()
	return end, used + i
}

// skipPast returns the index of the last byte of the first close after i, or
// the end of the line: arithmetic shifts (`$((1 << 16))`) are not openers.
func skipPast(line string, i int, closer string) int {
	if at := strings.Index(line[i:], closer); at >= 0 {
		return i + at + len(closer) - 1
	}
	return len(line) - 1
}
