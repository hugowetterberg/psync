package filesync_test

import (
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hugowetterberg/psync/internal/filesync"
)

// A project deleted on one machine goes to the other's trash with one
// rename, ignored content and all, and can be restored from there.
func TestDeletedProjectGoesToTrashAsAUnit(t *testing.T) {
	a := startPeer(t, "a", filesync.Options{})
	b := startPeer(t, "b", filesync.Options{})

	a.write("gone/src/main.go", "package main")
	a.write("gone/src/util/util.go", "package util")
	a.write("gone/readme", "readme")
	a.write("stays/readme", "another project")

	pairAll(t, a, b)
	converge(t, a, b)

	// Ignored by the built-in defaults: never synced, and only on b.
	b.write("gone/node_modules/dep/index.js", "a dependency")

	a.remove("gone")
	a.scan()

	eventually(t, "the project to go on b", func() bool {
		return !b.exists("gone")
	})

	items, err := b.Daemon.Sync().Trash(t.Context())
	must(t, err)

	if len(items) != 1 || items[0].Project != "gone" || items[0].Path != "" ||
		items[0].Reason != "project-deleted" || items[0].Peer != a.ID() {
		t.Fatalf("b's trash: %+v", items)
	}

	for rel, want := range map[string]string{
		"src/main.go":               "package main",
		"src/util/util.go":          "package util",
		"readme":                    "readme",
		"node_modules/dep/index.js": "a dependency",
	} {
		data, err := os.ReadFile(b.path(".psync/trash/" + items[0].ID + "/" + rel))
		if err != nil || string(data) != want {
			t.Errorf("trashed %s: %q, %v", rel, data, err)
		}
	}

	tree := converge(t, a, b)

	if _, ok := tree["stays/readme"]; !ok || len(tree) != 2 {
		t.Fatalf("after the deletion: %v", tree)
	}

	// Restored, it is a project again on both machines.
	must(t, b.Daemon.Sync().RestoreTrash(t.Context(), items[0].ID))

	if b.read("gone/node_modules/dep/index.js") != "a dependency" {
		t.Fatal("the ignored content did not come back with the project")
	}

	// Ignored, so only on b; out of the way for comparing the trees.
	b.remove("gone/node_modules")

	tree = converge(t, a, b)

	if _, ok := tree["gone/src/util/util.go"]; !ok {
		t.Fatalf("after the restore: %v", tree)
	}
}

// A project that holds something the deleting peer has not seen is not
// moved away: what the peer deleted goes, file by file, and the rest
// stays and travels back.
func TestDeletedProjectWithUnseenContentStays(t *testing.T) {
	a := startPeer(t, "a", filesync.Options{})
	b := startPeer(t, "b", filesync.Options{})

	a.write("proj/readme", "readme")
	a.write("proj/src/main.go", "package main")

	pairAll(t, a, b)
	converge(t, a, b)

	// Written on b a moment before the deletion arrives, and not yet
	// scanned.
	b.write("proj/notes.txt", "written on b")

	a.remove("proj")
	a.scan()

	eventually(t, "a's files to go on b", func() bool {
		return !b.exists("proj/readme") && !b.exists("proj/src/main.go")
	})

	if b.read("proj/notes.txt") != "written on b" {
		t.Fatal("b lost a file a had not seen")
	}

	tree := converge(t, a, b)

	if _, ok := tree["proj/notes.txt"]; !ok {
		t.Fatalf("the file did not travel back: %v", tree)
	}

	items, err := b.Daemon.Sync().Trash(t.Context())
	must(t, err)

	for _, it := range items {
		if it.Path == "" {
			t.Fatalf("the project went to the trash whole: %+v", it)
		}
	}
}

// A directory deleted on one machine goes on the other even when the
// other's announcement of what was in it has not been acknowledged yet.
// The deleting peer's tombstones for the content show it had seen it;
// keeping the directory would give it a new version that brings it back
// on every machine.
func TestDirectoryDeletedBeforeTheAnnouncementIsAcknowledged(t *testing.T) {
	var (
		hold    atomic.Bool
		release = make(chan struct{})
		once    sync.Once
	)

	unhold := func() {
		once.Do(func() {
			hold.Store(false)
			close(release)
		})
	}

	a := startPeer(t, "a", filesync.Options{
		BeforeApply: func(_, _, _ string) {
			if hold.Load() {
				<-release
			}
		},
	})
	b := startPeer(t, "b", filesync.Options{})

	// Cleanups run last first: a's worker is released before the daemons
	// are stopped, or stopping a would wait for it.
	t.Cleanup(unhold)

	a.write("proj/keep.txt", "keep")

	pairAll(t, a, b)
	converge(t, a, b)

	// From here a applies nothing of b's, and so acknowledges nothing:
	// b's announcement of the directory's content stays unacknowledged.
	hold.Store(true)

	a.write("proj/dir/inner.txt", "inner")
	a.scan()

	eventually(t, "the directory to reach b", func() bool {
		return b.exists("proj/dir/inner.txt")
	})

	a.remove("proj/dir")
	a.scan()

	eventually(t, "the directory to go on b", func() bool {
		return !b.exists("proj/dir")
	})

	unhold()
	converge(t, a, b)

	if a.exists("proj/dir") || b.exists("proj/dir") {
		t.Error("the deleted directory came back")
	}
}
