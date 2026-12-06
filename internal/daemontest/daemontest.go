// Package daemontest runs psync daemons inside a test, each with its own
// temporary state directory, config directory and socket, so that tests can
// put several peers on one machine.
package daemontest

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/hugowetterberg/psync/internal/config"
	"github.com/hugowetterberg/psync/internal/daemon"
	"github.com/hugowetterberg/psync/internal/localapi"
)

// Instance is a daemon running in the test process.
type Instance struct {
	Name   string
	Config config.Config
	Daemon *daemon.Daemon
	// Client talks to the instance's local API over its socket, the way
	// the CLI and the desktop app do.
	Client localapi.Clients

	cancel context.CancelFunc
	done   chan error
}

// Option changes how Start sets an instance up.
type Option func(*setup)

type setup struct {
	cfg        config.Config
	migrations fs.FS
	level      slog.Level
}

// WithConfig sets locations explicitly. Fields left empty get fresh
// temporary directories. Passing another instance's StateDir is how a test
// restarts a daemon on existing state.
func WithConfig(cfg config.Config) Option {
	return func(s *setup) { s.cfg = cfg }
}

// WithMigrations replaces the embedded schema migrations.
func WithMigrations(fsys fs.FS) Option {
	return func(s *setup) { s.migrations = fsys }
}

// WithLogLevel sets the level of the test log output. Defaults to debug.
func WithLogLevel(l slog.Level) Option {
	return func(s *setup) { s.level = l }
}

// NewConfig returns a configuration with fresh temporary directories. The
// socket lives under os.TempDir rather than t.TempDir, because unix socket
// paths are limited to 107 bytes and test names make t.TempDir long.
func NewConfig(t testing.TB) config.Config {
	t.Helper()

	base := t.TempDir()

	sockDir, err := os.MkdirTemp("", "psync-sock-")
	if err != nil {
		t.Fatalf("create socket directory: %v", err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })

	return config.Config{
		StateDir:   filepath.Join(base, "state"),
		ConfigDir:  filepath.Join(base, "config"),
		SocketPath: filepath.Join(sockDir, config.SocketName),
	}
}

// Logger returns a logger that writes through t, tagged with the instance
// name so that output from several daemons can be told apart.
func Logger(t testing.TB, name string, level slog.Level) *slog.Logger {
	return slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{
		Level: level,
	})).With("instance", name)
}

// Open opens a daemon without starting it, for tests that expect Open to
// fail. A daemon it does open is closed when the test ends.
func Open(t testing.TB, name string, opts ...Option) (*daemon.Daemon, config.Config, error) {
	t.Helper()

	s := setup{level: slog.LevelDebug}
	for _, o := range opts {
		o(&s)
	}

	fresh := NewConfig(t)

	cfg := s.cfg
	if cfg.StateDir == "" {
		cfg.StateDir = fresh.StateDir
	}

	if cfg.ConfigDir == "" {
		cfg.ConfigDir = fresh.ConfigDir
	}

	if cfg.SocketPath == "" {
		cfg.SocketPath = fresh.SocketPath
	}

	cfg, err := cfg.Resolve()
	if err != nil {
		t.Fatalf("resolve config: %v", err)
	}

	d, err := daemon.Open(t.Context(), daemon.Options{
		Config:     cfg,
		Logger:     Logger(t, name, s.level),
		Migrations: s.migrations,
	})
	if err != nil {
		return nil, cfg, err
	}

	t.Cleanup(func() { _ = d.Close() })

	return d, cfg, nil
}

// Start opens a daemon and serves it until the test ends. It fails the
// test if the daemon cannot start.
func Start(t testing.TB, name string, opts ...Option) *Instance {
	t.Helper()

	d, cfg, err := Open(t, name, opts...)
	if err != nil {
		t.Fatalf("start daemon %q: %v", name, err)
	}

	// Not t.Context: that is cancelled before cleanups run, and Stop
	// should be what ends the daemon.
	ctx, cancel := context.WithCancel(context.Background())

	inst := Instance{
		Name:   name,
		Config: cfg,
		Daemon: d,
		Client: localapi.NewClients(cfg.SocketPath),
		cancel: cancel,
		done:   make(chan error, 1),
	}

	go func() {
		inst.done <- d.Serve(ctx)
	}()

	t.Cleanup(func() {
		err := inst.Stop()
		if err != nil {
			t.Errorf("stop daemon %q: %v", name, err)
		}
	})

	return &inst
}

// Stop shuts the daemon down and waits for it. Calling it again returns
// nil.
func (inst *Instance) Stop() error {
	if inst.done == nil {
		return nil
	}

	inst.cancel()

	err := <-inst.done
	inst.done = nil

	if errors.Is(err, context.Canceled) {
		return nil
	}

	return err
}
