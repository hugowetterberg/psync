package rules_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/hugowetterberg/psync/internal/db"
	"github.com/hugowetterberg/psync/internal/rules"
)

func TestPatternMatch(t *testing.T) {
	cases := []struct {
		pattern string
		path    string
		isDir   bool
		want    bool
	}{
		{"*.log", "a.log", false, true},
		{"*.log", "x/y/a.log", false, true},
		{"*.log", "a.log.txt", false, false},
		{"build/", "build", true, true},
		{"build/", "build", false, false},
		{"build/", "src/build", true, true},
		{"/build", "build", true, true},
		{"/build", "src/build", true, false},
		{"doc/*.txt", "doc/a.txt", false, true},
		{"doc/*.txt", "doc/x/a.txt", false, false},
		{"doc/*.txt", "y/doc/a.txt", false, false},
		{"**/foo", "foo", false, true},
		{"**/foo", "a/b/foo", false, true},
		{"foo/**", "foo/a", false, true},
		{"foo/**", "foo/a/b", false, true},
		{"foo/**", "foo", true, false},
		{"a/**/b", "a/b", false, true},
		{"a/**/b", "a/x/y/b", false, true},
		{"a/**/b", "a/x/y/c", false, false},
		{"?.txt", "a.txt", false, true},
		{"?.txt", "ab.txt", false, false},
		{"[abc].txt", "b.txt", false, true},
		{"[!abc].txt", "b.txt", false, false},
		{"[!abc].txt", "d.txt", false, true},
		{`\#hash`, "#hash", false, true},
		{`\!bang`, "!bang", false, true},
		{"trailing   ", "trailing", false, true},
		{`space\ `, "space ", false, true},
		{"*.sync-conflict-*", "notes.sync-conflict-20240101-123456-ABCDEF.md", false, true},
		{".syncthing.*.tmp", "dir/.syncthing.foo.txt.tmp", false, true},
		{"data/*.parquet", "data/x.parquet", false, true},
		{"a*b", "a/b", false, false},
	}

	for _, c := range cases {
		p, err := rules.ParsePattern(c.pattern)
		if err != nil {
			t.Fatalf("parse %q: %v", c.pattern, err)
		}

		got := p.Match(c.path, c.isDir)
		if got != c.want {
			t.Errorf("%q matching %q (dir %v) = %v, want %v",
				c.pattern, c.path, c.isDir, got, c.want)
		}
	}
}

func TestParsePatternErrors(t *testing.T) {
	for _, s := range []string{"", "   ", "# comment", "!", "/", "a//b", "[a"} {
		_, err := rules.ParsePattern(s)
		if !errors.Is(err, rules.ErrBadPattern) {
			t.Errorf("ParsePattern(%q) = %v, want ErrBadPattern", s, err)
		}
	}
}

func TestParseLines(t *testing.T) {
	ps, err := rules.ParseLines("# deps\nnode_modules/\n\n*.log\r\n!keep.log\n")
	if err != nil {
		t.Fatal(err)
	}

	if len(ps) != 3 || !ps[2].Negate {
		t.Fatalf("unexpected patterns: %+v", ps)
	}
}

func layer(t *testing.T, tier rules.Tier, kind rules.Kind, patterns ...string) []rules.Rule {
	t.Helper()

	var out []rules.Rule

	for _, s := range patterns {
		p, err := rules.ParsePattern(s)
		if err != nil {
			t.Fatal(err)
		}

		out = append(out, rules.Rule{Kind: kind, Tier: tier, Pattern: p})
	}

	return out
}

func TestDefaultsAndLayering(t *testing.T) {
	m := rules.NewMatcher(rules.Defaults(rules.Ignore))

	for _, p := range []string{
		"node_modules", "web/node_modules", ".venv", "py/.venv",
		".stfolder", ".stversions", "sub/.stversions",
	} {
		if !m.Path(p, true).Matched {
			t.Errorf("default rules do not ignore %q", p)
		}
	}

	for _, p := range []string{
		".stignore", "a.sync-conflict-20240101-000000-XXXXXXX.txt",
		"sub/.syncthing.file.tmp", "node_modules/x/index.js",
		".stfolder", ".stversions/a~20240101-000000.txt", "~syncthing~a.txt.tmp",
	} {
		if !m.Path(p, false).Matched {
			t.Errorf("default rules do not ignore %q", p)
		}
	}

	if m.Path("src/main.go", false).Matched {
		t.Error("default rules ignore an ordinary file")
	}

	// A project rule re-includes a dependency tree the defaults ignore,
	// and a later tier overrides an earlier one.
	all := rules.Defaults(rules.Ignore)
	all = append(all, layer(t, rules.TierGlobal, rules.Ignore, "*.log")...)
	all = append(all, layer(t, rules.TierParent, rules.Ignore, "!keep.log")...)
	all = append(all, layer(t, rules.TierProject, rules.Ignore, "!node_modules/", "secret/")...)

	m = rules.NewMatcher(all)

	if m.Path("web/node_modules/x/index.js", false).Matched {
		t.Error("project tier did not re-include node_modules")
	}

	if m.Path(".venv/bin/python", false).Matched == false {
		t.Error(".venv should still be ignored")
	}

	if !m.Path("x/debug.log", false).Matched {
		t.Error("global *.log not applied")
	}

	if m.Path("x/keep.log", false).Matched {
		t.Error("parent tier negation not applied")
	}

	res := m.Path("secret/a/b.txt", false)
	if !res.Matched || res.Via != "secret" || res.Rule.Tier != rules.TierProject {
		t.Errorf("ancestor exclusion: %+v", res)
	}
}

func TestExcludedDirectoryCannotBeReincluded(t *testing.T) {
	all := layer(t, rules.TierGlobal, rules.Ignore, "build/", "!build/keep.txt")
	m := rules.NewMatcher(all)

	if !m.Path("build/keep.txt", false).Matched {
		t.Error("a file inside an excluded directory was re-included")
	}

	if m.Self("build/keep.txt", false).Matched {
		t.Error("Self should see only the negation")
	}
}

func TestDemoteDefaults(t *testing.T) {
	e := &rules.Engine{
		Ignore: rules.NewMatcher(rules.Defaults(rules.Ignore)),
		Demote: rules.NewMatcher(rules.Defaults(rules.Demote)),
	}

	if !e.Demoted("vendor") || !e.Demoted("rust/target/debug") {
		t.Error("vendor and target are not demoted by default")
	}

	if e.Demoted("src") {
		t.Error("src demoted")
	}

	if !e.Ignored("node_modules/a", false) {
		t.Error("engine does not ignore node_modules")
	}
}

func openDB(t *testing.T) *sql.DB {
	t.Helper()

	conn, _, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "psync.db"),
		db.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = conn.Close() })

	return conn
}

func TestStore(t *testing.T) {
	ctx := t.Context()
	s := rules.NewStore(openDB(t))

	_, err := s.Add(ctx, rules.Ignore, rules.Global(), "*.log")
	if err != nil {
		t.Fatal(err)
	}

	_, err = s.Add(ctx, rules.Ignore, rules.ParentFolder("f1"), "tmp/")
	if err != nil {
		t.Fatal(err)
	}

	r, err := s.Add(ctx, rules.Ignore, rules.ProjectScope("f1", "p"), "!node_modules/")
	if err != nil {
		t.Fatal(err)
	}

	_, err = s.Add(ctx, rules.Demote, rules.ProjectScope("f1", "p"), "data/")
	if err != nil {
		t.Fatal(err)
	}

	_, err = s.Add(ctx, rules.Ignore, rules.ProjectScope("f1", "other"), "src/")
	if err != nil {
		t.Fatal(err)
	}

	_, err = s.Add(ctx, rules.Ignore, rules.Scope{Tier: rules.TierProject}, "x")
	if err == nil {
		t.Error("project rule without folder accepted")
	}

	_, err = s.Add(ctx, rules.Ignore, rules.Global(), "a//b")
	if !errors.Is(err, rules.ErrBadPattern) {
		t.Errorf("bad pattern: %v", err)
	}

	e, err := s.Engine(ctx, "f1", "p")
	if err != nil {
		t.Fatal(err)
	}

	checks := []struct {
		path  string
		isDir bool
		want  bool
	}{
		{"a.log", false, true},
		{"tmp", true, true},
		{"node_modules/x", false, false},
		{"src", true, false},
	}

	for _, c := range checks {
		if got := e.Ignored(c.path, c.isDir); got != c.want {
			t.Errorf("Ignored(%q) = %v, want %v", c.path, got, c.want)
		}
	}

	if !e.Demoted("data") {
		t.Error("project demotion rule not loaded")
	}

	// Another parent folder sees only the global tier.
	e2, err := s.Engine(ctx, "f2", "p")
	if err != nil {
		t.Fatal(err)
	}

	if e2.Ignored("tmp", true) || !e2.Ignored("node_modules", true) {
		t.Error("rules leaked between parent folders")
	}

	err = s.Delete(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}

	err = s.Delete(ctx, r.ID)
	if !errors.Is(err, rules.ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}

	e, err = s.Engine(ctx, "f1", "p")
	if err != nil {
		t.Fatal(err)
	}

	if !e.Ignored("node_modules/x", false) {
		t.Error("deleted re-include still applied")
	}
}
