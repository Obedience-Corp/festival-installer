package shellsetup

import (
	"strings"
	"testing"
)

func TestEnsureMarkedAtEnd(t *testing.T) {
	block := Marked(ShimBegin, ShimEnd, "line")
	other := Marked(ShimBegin, ShimEnd, "other")
	cases := []struct {
		name, in, want string
	}{
		{"absent", "a\nb\n", "a\nb\n" + block},
		{"absent without final newline", "a\nb", "a\nb\n" + block},
		{"empty file", "", block},
		{"present and last, unchanged", "a\n" + block, "a\n" + block},
		{"present and last, replaced in place", "a\n" + other, "a\n" + block},
		{"present with lines after", "a\n" + other + "b\nc\n", "a\nb\nc\n" + block},
		{"present with lines after, no final newline", "a\n" + other + "b", "a\nb\n" + block},
		{"whitespace tail counts as end", "a\n" + block + "\n  \n", "a\n" + block + "\n  \n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EnsureMarkedAtEnd(tc.in, ShimBegin, ShimEnd, block)
			if err != nil || got != tc.want {
				t.Fatalf("got %q %v, want %q", got, err, tc.want)
			}
		})
	}
	for _, broken := range []string{"a\n" + ShimBegin + "\nb\n", "a\n" + ShimEnd + "\n", block + block, ShimEnd + "\n" + ShimBegin + "\n"} {
		in := broken
		got, err := EnsureMarkedAtEnd(in, ShimBegin, ShimEnd, block)
		if err == nil || got != "" || in != broken {
			t.Fatalf("broken markers accepted: %q -> %q %v", broken, got, err)
		}
		if !strings.Contains(err.Error(), "festival provider shims") {
			t.Fatalf("error does not name the block: %v", err)
		}
	}
	main := Block("source helper")
	in := "x\n" + main + other + "y\n"
	got, err := EnsureMarkedAtEnd(in, ShimBegin, ShimEnd, block)
	if err != nil || got != "x\n"+main+"y\n"+block {
		t.Fatalf("main block moved or changed: %q %v", got, err)
	}
}

func TestShimBlockText(t *testing.T) {
	dir := "/home/u/it's a dir/shims"
	for _, shell := range []string{"bash", "zsh"} {
		text := ShimBlock(shell, dir)
		q := Quote(shell, dir)
		if !strings.HasPrefix(text, ShimBegin+"\n") || !strings.HasSuffix(text, ShimEnd+"\n") {
			t.Fatalf("%s: markers: %q", shell, text)
		}
		if !strings.Contains(text, "case $- in *i*)") || strings.Count(text, q) != 2 || !strings.Contains(text, "export PATH") {
			t.Fatalf("%s: body: %q", shell, text)
		}
	}
	text := ShimBlock("fish", dir)
	if !strings.HasPrefix(text, ShimBegin+"\n") || !strings.HasSuffix(text, ShimEnd+"\n") {
		t.Fatalf("fish markers: %q", text)
	}
	q := Quote("fish", dir)
	if !strings.Contains(text, "if status is-interactive\n") || !strings.Contains(text, "set -l __festival_path "+q+"\n") || !strings.Contains(text, "test \"$__festival_entry\" = "+q+";") || strings.Contains(text, "string match") {
		t.Fatalf("fish body: %q", text)
	}
}

func TestMarkersInsideHeredocAreRefused(t *testing.T) {
	block := Marked(ShimBegin, ShimEnd, "line")
	for _, text := range []string{
		"cat <<'EOF' >/dev/null\n" + block + "EOF\n",
		"cat <<EOF\n" + block + "EOF\n",
		"cat <<-\"END\"\n" + block + "\tEND\n",
		"x=1; cat << EOF | wc -l\n" + block + "EOF\n",
		": it's here <<EOF\n" + block + "EOF'\n",
		"echo 'one\n" + block + "'\n",
		"x=\"one\n" + block + "\"\n",
		"cat >/dev/null <<EOF\nbody\nEOF\r\n" + block,
	} {
		if _, err := EnsureShimAtEnd(text, false, block); err == nil || !strings.Contains(err.Error(), "here-document") {
			t.Fatalf("markers inside a here-document were taken for the block: %q %v", text, err)
		}
		if _, err := MergeShim(text, false, ""); err == nil {
			t.Fatalf("removal would cut a here-document: %q", text)
		}
	}
	for _, before := range []string{
		"cat <<'EOF'\nhello\nEOF\n",
		"echo \"a << b\"\n",
		"echo 'a << b'\n",
		"# cat <<EOF\n",
		"cat <<< \"here string\"\n",
		"ulimit -n $((1 << 16))\n",
		"x=$((1<<16))\n",
		"(( HISTSIZE = 1 << 20 ))\n",
		"y=$[1 << 2]\n",
		"PS1='line one\nline two'\n",
		"echo don\\'t\n",
		"x=$'it\\'s'\n",
		"x=1;# it's\n",
		"echo \"it's\"\n",
		"echo \"a\\\"b's\"\n",
		"# it's a comment\n",
		"cat <<EOF\nit's\nEOF\n",
		"cat <<EOF\r\nbody\r\nEOF\n",
	} {
		got, err := EnsureShimAtEnd(before+block+"tail\n", false, block)
		if err != nil || got != before+"tail\n"+block {
			t.Fatalf("a closed or look-alike here-document hid the block: %q -> %q %v", before, got, err)
		}
	}
}

func TestMainBlockIgnoresHeredocLookAlikes(t *testing.T) {
	for _, before := range []string{
		"ulimit -n $((1 << 16))\n",
		"x=$((1<<16))\n",
		"(( HISTSIZE = 1 << 20 ))\n",
		"y=$[1 << 2]\n",
		"echo \"a << b\"\n",
		"# cat <<EOF\n",
		"cat <<< here\n",
		"cat <<'EOF'\n" + Begin + "\nEOF\n",
	} {
		got, err := Merge(before+Block("old")+"tail\n", Block("new"))
		if !strings.HasPrefix(before, "cat <<'EOF'") && (err != nil || got != before+Block("new")+"tail\n") {
			t.Fatalf("main block after %q: %q %v", before, got, err)
		}
	}
}

func TestShimHeredocCheckSkipsFish(t *testing.T) {
	block := Marked(ShimBegin, ShimEnd, "line")
	text := "printf '%s\\n' '<<EOF'\n" + block + "tail\n"
	if _, err := EnsureShimAtEnd(text, true, block); err != nil {
		t.Fatalf("fish file scanned for here-documents: %v", err)
	}
	posix := "cat <<EOF\n" + block + "EOF\n"
	if _, err := EnsureShimAtEnd(posix, true, block); err != nil {
		t.Fatalf("fish has no here-documents, the markers are the block: %v", err)
	}
	if _, err := EnsureShimAtEnd(posix, false, block); err == nil {
		t.Fatal("POSIX here-document not refused")
	}
}
