package main_test

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hugowetterberg/psync/internal/daemontest"
	"github.com/hugowetterberg/psync/internal/systemd"

	_ "modernc.org/sqlite"
)

// TestUnderSystemdUserUnit runs the real binary as a systemd user unit,
// rendered from the unit psync ships, against temporary directories. It
// checks that the daemon starts (Type=notify readiness), creates and
// migrates its database, logs to journald natively, and that a database
// with a newer schema is refused without a restart loop.
//
// It needs a systemd user manager and changes the user's runtime unit
// directory, so it is opt-in: PSYNC_TEST_SYSTEMD=1 go test ./cmd/psync.
func TestUnderSystemdUserUnit(t *testing.T) {
	if os.Getenv("PSYNC_TEST_SYSTEMD") == "" {
		t.Skip("set PSYNC_TEST_SYSTEMD=1 to run the daemon under a systemd user unit")
	}

	runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
	if runtimeDir == "" {
		t.Fatal("XDG_RUNTIME_DIR is not set")
	}

	// The binary is the point here: systemd has to exec it.
	bin := filepath.Join(t.TempDir(), "psync")

	build := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")

	out, err := build.CombinedOutput()
	if err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	cfg := daemontest.NewConfig(t)
	unitName := fmt.Sprintf("psync-test-%d-%d.service", os.Getpid(), time.Now().UnixNano())
	unitDir := filepath.Join(runtimeDir, "systemd", "user")
	unitPath := filepath.Join(unitDir, unitName)

	var unit bytes.Buffer

	err = systemd.WriteUnit(&unit, systemd.UnitOptions{
		Exec: bin,
		GlobalArgs: []string{
			"--state-dir=" + cfg.StateDir,
			"--config-dir=" + cfg.ConfigDir,
			"--socket=" + cfg.SocketPath,
		},
		Environment: []string{"PSYNC_LOG_LEVEL=debug", "PSYNC_PEER_ADDR=127.0.0.1:0", "PSYNC_MCP_ADDR=127.0.0.1:0"},
	})
	if err != nil {
		t.Fatal(err)
	}

	err = os.MkdirAll(unitDir, 0o755)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(unitPath, unit.Bytes(), 0o644)
	if err != nil {
		t.Fatal(err)
	}

	systemctl := func(args ...string) (string, error) {
		out, err := exec.CommandContext(t.Context(), "systemctl",
			append([]string{"--user"}, args...)...).CombinedOutput()

		return strings.TrimSpace(string(out)), err
	}

	t.Cleanup(func() {
		_, _ = systemctl("stop", unitName)
		_, _ = systemctl("reset-failed", unitName)
		_ = os.Remove(unitPath)
		_, _ = systemctl("daemon-reload")
	})

	if out, err := systemctl("daemon-reload"); err != nil {
		t.Fatalf("daemon-reload: %v: %s", err, out)
	}

	// Type=notify: start returns once the daemon has sent READY=1.
	if out, err := systemctl("start", unitName); err != nil {
		t.Fatalf("start: %v: %s", err, out)
	}

	if out, _ := systemctl("is-active", unitName); out != "active" {
		t.Fatalf("unit is %q", out)
	}

	if _, err := os.Stat(cfg.DatabasePath()); err != nil {
		t.Fatalf("database not created: %v", err)
	}

	info, err := exec.CommandContext(t.Context(), bin,
		"--socket", cfg.SocketPath, "info").CombinedOutput()
	if err != nil || !strings.Contains(string(info), cfg.StateDir) {
		t.Fatalf("info: %v\n%s", err, info)
	}

	waitForJournal(t, unitName, func(e map[string]any) bool {
		return e["MESSAGE"] == "daemon ready" && e["STATE_DIR"] == cfg.StateDir
	})

	if out, err := systemctl("stop", unitName); err != nil {
		t.Fatalf("stop: %v: %s", err, out)
	}

	// Pretend a newer psync migrated the database.
	conn, err := sql.Open("sqlite", cfg.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}

	_, err = conn.ExecContext(t.Context(),
		`INSERT INTO schema_migrations(id, applied_at) VALUES ('29990101000000_future', 0)`)
	_ = conn.Close()

	if err != nil {
		t.Fatal(err)
	}

	if _, err := systemctl("start", unitName); err == nil {
		t.Fatal("unit started on a newer schema")
	}

	// RestartPreventExitStatus keeps it from restarting.
	time.Sleep(6 * time.Second)

	show, _ := systemctl("show", "-p", "ActiveState,ExecMainStatus,NRestarts", unitName)
	for _, want := range []string{"ActiveState=failed", "ExecMainStatus=3", "NRestarts=0"} {
		if !strings.Contains(show, want) {
			t.Errorf("unit state lacks %s:\n%s", want, show)
		}
	}

	waitForJournal(t, unitName, func(e map[string]any) bool {
		msg, _ := e["MESSAGE"].(string)
		errField, _ := e["ERR"].(string)

		return msg == "daemon failed" &&
			strings.Contains(errField, "newer than this psync knows")
	})
}

func waitForJournal(t *testing.T, unit string, match func(map[string]any) bool) {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)

	for {
		out, err := exec.CommandContext(t.Context(), "journalctl", "--user",
			"-u", unit, "-o", "json", "--no-pager").Output()
		if err != nil {
			t.Fatalf("journalctl: %v", err)
		}

		sc := bufio.NewScanner(bytes.NewReader(out))
		sc.Buffer(make([]byte, 1<<20), 1<<20)

		for sc.Scan() {
			var e map[string]any

			if json.Unmarshal(sc.Bytes(), &e) == nil && match(e) {
				return
			}
		}

		if time.Now().After(deadline) {
			t.Fatalf("no matching journal entry for %s:\n%s", unit, out)
		}

		time.Sleep(200 * time.Millisecond)
	}
}
