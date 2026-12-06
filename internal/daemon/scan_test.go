package daemon_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hugowetterberg/psync/internal/daemontest"
	"github.com/hugowetterberg/psync/internal/scanner"
)

// Two daemons in one process scan their own copies of a parent folder into
// their own indexes.
func TestDaemonsScanTheirOwnFolders(t *testing.T) {
	for _, name := range []string{"a", "b"} {
		inst := daemontest.Start(t, name)
		ctx := t.Context()

		parent := t.TempDir()

		err := os.MkdirAll(filepath.Join(parent, "proj"), 0o755)
		if err != nil {
			t.Fatal(err)
		}

		err = os.WriteFile(filepath.Join(parent, "proj", name+".txt"), []byte(name), 0o644)
		if err != nil {
			t.Fatal(err)
		}

		err = scanner.PrepareFolder(parent)
		if err != nil {
			t.Fatal(err)
		}

		f, err := inst.Daemon.Index().AddFolder(ctx, "shared", parent)
		if err != nil {
			t.Fatal(err)
		}

		res, err := inst.Daemon.Scanner().ScanFolder(ctx, f)
		if err != nil {
			t.Fatal(err)
		}

		if len(res.Projects) != 1 || len(res.Projects[0].Changes) != 1 ||
			res.Projects[0].Changes[0].Path != name+".txt" {
			t.Errorf("%s: scan result %+v", name, res.Projects)
		}
	}
}
