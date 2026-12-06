package mcpserver

import (
	"strings"
	"testing"

	"github.com/hugowetterberg/psync/internal/index"
	"github.com/hugowetterberg/psync/internal/rules"
)

func TestUnifiedDiff(t *testing.T) {
	cases := []struct {
		name, a, b, want string
	}{
		{"equal", "x\ny\n", "x\ny\n", ""},
		{"change", "1\n2\n3\n", "1\ntwo\n3\n",
			"--- a\n+++ b\n@@ -1,3 +1,3 @@\n 1\n-2\n+two\n 3\n"},
		{"from nothing", "", "new\n",
			"--- a\n+++ b\n@@ -0,0 +1 @@\n+new\n"},
		{"to nothing", "old\n", "",
			"--- a\n+++ b\n@@ -1 +0,0 @@\n-old\n"},
		{"no final newline", "a\nb", "a\nc",
			"--- a\n+++ b\n@@ -1,2 +1,2 @@\n a\n-b\n\\ No newline at end of file\n+c\n\\ No newline at end of file\n"},
		{"two hunks",
			"1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n", "x\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\ny\n",
			"--- a\n+++ b\n@@ -1,4 +1,4 @@\n-1\n+x\n 2\n 3\n 4\n@@ -9,4 +9,4 @@\n 9\n 10\n 11\n-12\n+y\n"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := unifiedDiff("a", c.a, "b", c.b); got != c.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

// A diff beyond the edit-distance bound still says what changed.
func TestUnifiedDiffGivesUp(t *testing.T) {
	var a, b strings.Builder

	for i := range 3 * maxEditDistance {
		a.WriteString("a" + strings.Repeat("x", i%7) + "\n")
		b.WriteString("b" + strings.Repeat("y", i%5) + "\n")
	}

	got := unifiedDiff("a", a.String(), "b", b.String())
	if strings.Count(got, "\n-a") != 3*maxEditDistance || strings.Count(got, "\n+b") != 3*maxEditDistance {
		t.Errorf("replacement diff: %d removed, %d added:\n%.300s", strings.Count(got, "\n-a"), strings.Count(got, "\n+b"), got)
	}
}

func TestIsBinary(t *testing.T) {
	for in, want := range map[string]bool{
		"plain text\n":       false,
		"utf-8: åäö ✓":       false,
		"nul\x00byte":        true,
		"\xff\xfe\xfd\xfcxx": true,
		// A rune cut off at the end of what was read.
		"cut " + string([]byte("✓")[:2]): false,
	} {
		if got := isBinary([]byte(in)); got != want {
			t.Errorf("isBinary(%q) = %v", in, got)
		}
	}
}

func TestLocate(t *testing.T) {
	folders := []index.Folder{
		{ID: 1, FolderID: "projects", Path: "/home/u/Projects"},
		{ID: 2, FolderID: "nested", Path: "/home/u/Projects/big/sub"},
	}

	cases := map[string]string{
		"/home/u/Projects/psync":               "projects psync ",
		"/home/u/Projects/psync/":              "projects psync ",
		"/home/u/Projects/psync/cmd/main.go":   "projects psync cmd/main.go",
		"/home/u/Projects/big/sub/inner/x":     "nested inner x",
		"/home/u/Projects":                     "error",
		"/home/u/Projects/.psync/trash":        "error",
		"/home/u/Projectsx/a":                  "error",
		"/home/u/Projects/p/.GIT/hooks/commit": "error",
		"/elsewhere":                           "error",
	}

	for in, want := range cases {
		loc, err := resolvePath(folders, in)

		got := "error"
		if err == nil {
			got = loc.Folder.FolderID + " " + loc.Project + " " + loc.Rel
		}

		if got != want {
			t.Errorf("%s: got %q, want %q (err %v)", in, got, want, err)
		}
	}
}

func TestAllowedHost(t *testing.T) {
	for host, want := range map[string]bool{
		"127.0.0.1:8485":   true,
		"localhost:8485":   true,
		"LOCALHOST:8485":   true,
		"[::1]:8485":       true,
		"127.0.0.2:8485":   true,
		"127.0.0.1:8486":   false,
		"127.0.0.1":        false,
		"evil.test:8485":   false,
		"localhost.:8485":  false,
		"10.0.0.1:8485":    false,
		"localhost.evil:1": false,
	} {
		if got := allowedHost(host, "8485"); got != want {
			t.Errorf("allowedHost(%q) = %v", host, got)
		}
	}
}

func TestEscapePattern(t *testing.T) {
	for _, p := range []string{"data/big.bin", "odd [1]/a*b?.bin", `back\slash`, "trailing  "} {
		pat, err := rules.ParsePattern("/" + escapePattern(p))
		if err != nil {
			t.Errorf("%q: %v", p, err)

			continue
		}

		if !pat.Match(p, false) {
			t.Errorf("pattern for %q does not match it", p)
		}

		if pat.Match(p+"x", false) || pat.Match("x"+p, false) {
			t.Errorf("pattern for %q matches more", p)
		}
	}
}
