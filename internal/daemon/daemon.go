// Package daemon runs a psync daemon: it owns the state directory, the
// database and the listeners.
//
// A daemon has no global state, so several can run in one process, each with
// its own directories and socket; internal/daemontest builds on that.
package daemon

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/hugowetterberg/psync/internal/activity"
	"github.com/hugowetterberg/psync/internal/config"
	"github.com/hugowetterberg/psync/internal/db"
	"github.com/hugowetterberg/psync/internal/gen/psync/local/v1/localv1connect"
	"github.com/hugowetterberg/psync/internal/identity"
	"github.com/hugowetterberg/psync/internal/index"
	"github.com/hugowetterberg/psync/internal/localapi"
	"github.com/hugowetterberg/psync/internal/peering"
	"github.com/hugowetterberg/psync/internal/rules"
	"github.com/hugowetterberg/psync/internal/scanner"
	"github.com/hugowetterberg/psync/internal/version"
	"golang.org/x/sys/unix"
)

// ErrAlreadyRunning is returned by Open when another daemon holds the state
// directory or serves the socket.
var ErrAlreadyRunning = errors.New("another psync daemon is running")

// Options controls Open.
type Options struct {
	// Config must be resolved (see config.Config.Resolve).
	Config config.Config
	Logger *slog.Logger
	// Migrations replaces the embedded schema migrations, for tests.
	Migrations fs.FS
	// ScannerOptions configure the scanner, such as its rate limits.
	ScannerOptions []scanner.Option
	// Peering tunes the peer service: name, announced addresses,
	// protocol range, pairing limits and intervals. Identity, DB, Logger
	// and ListenAddr are filled in by Open, the last from
	// Config.PeerAddr.
	Peering peering.Options
	// Activity tunes the activity states and the watcher: the state
	// timeouts, scan intervals and watch budget. Logger is filled in by
	// Open.
	Activity activity.Options
}

// Daemon is an opened psync daemon, ready to serve.
type Daemon struct {
	cfg    config.Config
	logger *slog.Logger

	lock     *os.File
	db       *sql.DB
	listener net.Listener
	server   *http.Server
	info     localapi.DaemonInfo
	identity *identity.Identity
	peers    *peering.Service

	index   *index.Index
	rules   *rules.Store
	scanner *scanner.Scanner

	activity *activity.Manager

	closeOnce sync.Once
	closeErr  error
}

// Open prepares the daemon: it creates the directories, takes the state
// lock, opens and migrates the database and binds the local API socket.
// When Open returns, the daemon is ready, and the caller may report
// readiness to systemd.
//
// A database written by a newer psync fails with db.ErrSchemaTooNew.
func Open(ctx context.Context, opts Options) (_ *Daemon, outErr error) {
	cfg := opts.Config

	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	d := Daemon{
		cfg:    cfg,
		logger: logger,
	}

	defer func() {
		if outErr != nil {
			_ = d.Close()
		}
	}()

	for _, dir := range []string{cfg.StateDir, cfg.ConfigDir} {
		tightened, err := config.EnsurePrivateDir(dir)
		if err != nil {
			return nil, err
		}

		if tightened {
			logger.WarnContext(ctx, "restricted directory mode to 0700",
				"dir", dir)
		}
	}

	err := d.takeLock()
	if err != nil {
		return nil, err
	}

	conn, res, err := db.Open(ctx, cfg.DatabasePath(), db.OpenOptions{
		Migrations: opts.Migrations,
		MigrateOptions: db.MigrateOptions{
			BackupDir: cfg.BackupDir(),
			Logger:    logger,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("open state database: %w", err)
	}

	d.db = conn
	d.index = index.New(conn)
	d.rules = rules.NewStore(conn)
	d.scanner = scanner.New(d.index, d.rules,
		append([]scanner.Option{scanner.WithLogger(logger)}, opts.ScannerOptions...)...)

	actOpts := opts.Activity
	actOpts.Logger = logger

	d.activity, err = activity.New(conn, d.index, d.scanner, d.rules, actOpts)
	if err != nil {
		return nil, fmt.Errorf("start activity manager: %w", err)
	}

	d.identity, err = identity.LoadOrCreate(cfg.StateDir)
	if err != nil {
		return nil, fmt.Errorf("load machine identity: %w", err)
	}

	peerOpts := opts.Peering
	peerOpts.Identity = d.identity
	peerOpts.DB = conn
	peerOpts.Logger = logger
	peerOpts.ListenAddr = cfg.PeerAddr

	d.peers, err = peering.New(ctx, peerOpts)
	if err != nil {
		return nil, err
	}

	d.info = localapi.DaemonInfo{
		Version:       version.Get(),
		PID:           os.Getpid(),
		StateDir:      cfg.StateDir,
		ConfigDir:     cfg.ConfigDir,
		SchemaVersion: res.SchemaVersion,
		Started:       time.Now(),
		ID:            d.identity.ID,
		Name:          d.peers.Name(),
		PeerAddress:   d.peers.Addr().String(),
		ProtocolMin:   d.peers.Protocols().Min,
		ProtocolMax:   d.peers.Protocols().Max,
	}

	err = d.listen(ctx)
	if err != nil {
		return nil, err
	}

	logger.InfoContext(ctx, "daemon ready",
		"version", d.info.Version,
		"state_dir", cfg.StateDir,
		"config_dir", cfg.ConfigDir,
		"socket", cfg.SocketPath,
		"peer_addr", d.peers.Addr().String(),
		"id", d.identity.ID,
		"schema_version", res.SchemaVersion,
		"migrations_applied", len(res.Applied))

	return &d, nil
}

// takeLock holds an exclusive flock on the state directory's lock file for
// the life of the daemon, so that two daemons never share a database.
func (d *Daemon) takeLock() error {
	path := filepath.Join(d.cfg.StateDir, "psync.lock")

	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("open lock file: %w", err)
	}

	err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		_ = f.Close()

		return fmt.Errorf("%w: state directory %q is locked",
			ErrAlreadyRunning, d.cfg.StateDir)
	}

	if err != nil {
		_ = f.Close()

		return fmt.Errorf("lock state directory: %w", err)
	}

	d.lock = f

	return nil
}

func (d *Daemon) listen(ctx context.Context) error {
	path := d.cfg.SocketPath

	err := config.CheckSocketPath(path)
	if err != nil {
		return err
	}

	_, err = config.EnsurePrivateDir(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("socket directory: %w", err)
	}

	// A socket file left behind by a daemon that died is removed, but one
	// that answers belongs to a daemon using another state directory.
	if _, err := os.Lstat(path); err == nil {
		var dialer net.Dialer

		c, err := dialer.DialContext(ctx, "unix", path)
		if err == nil {
			_ = c.Close()

			return fmt.Errorf("%w: socket %q is in use",
				ErrAlreadyRunning, path)
		}

		err = os.Remove(path)
		if err != nil {
			return fmt.Errorf("remove stale socket: %w", err)
		}
	}

	var lc net.ListenConfig

	l, err := lc.Listen(ctx, "unix", path)
	if err != nil {
		return fmt.Errorf("listen on %q: %w", path, err)
	}

	d.listener = l

	err = os.Chmod(path, 0o600)
	if err != nil {
		return fmt.Errorf("restrict socket mode: %w", err)
	}

	mux := http.NewServeMux()

	handlerOpts := []connect.HandlerOption{
		connect.WithReadMaxBytes(localapi.MaxMessageBytes),
	}

	mux.Handle(localv1connect.NewDaemonServiceHandler(
		localapi.NewDaemonService(d.info), handlerOpts...))
	mux.Handle(localv1connect.NewPeerServiceHandler(
		localapi.NewPeerService(d.peers), handlerOpts...))

	d.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(d.logger.Handler(), slog.LevelWarn),
	}

	return nil
}

// DB is the state database.
func (d *Daemon) DB() *sql.DB {
	return d.db
}

// Index is the local index of parent folders, projects and their entries.
func (d *Daemon) Index() *index.Index {
	return d.index
}

// Rules is the store of ignore and demotion rules.
func (d *Daemon) Rules() *rules.Store {
	return d.rules
}

// Scanner runs the cheap scan that keeps the index up to date.
func (d *Daemon) Scanner() *scanner.Scanner {
	return d.scanner
}

// Activity tracks which projects are active, inactive or dormant, and
// watches or schedules scans of them accordingly.
func (d *Daemon) Activity() *activity.Manager {
	return d.activity
}

// Config is the daemon's resolved configuration.
func (d *Daemon) Config() config.Config {
	return d.cfg
}

// Peers is the daemon's peer service.
func (d *Daemon) Peers() *peering.Service {
	return d.peers
}

// Info describes the daemon as the local API reports it.
func (d *Daemon) Info() localapi.DaemonInfo {
	return d.info
}

// Serve serves the local API and the peer listener until ctx is
// cancelled, then shuts down and closes the daemon.
func (d *Daemon) Serve(ctx context.Context) error {
	errc := make(chan error, 1)

	go func() {
		errc <- d.server.Serve(d.listener)
	}()

	peerCtx, stopPeers := context.WithCancel(ctx)
	defer stopPeers()

	peerErr := make(chan error, 1)

	go func() {
		peerErr <- d.peers.Serve(peerCtx)
	}()

	activityDone := make(chan struct{})

	go func() {
		defer close(activityDone)

		err := d.activity.Run(peerCtx)
		if err != nil {
			d.logger.Error("activity manager stopped", "err", err)
		}
	}()

	var serveErr error

	select {
	case <-ctx.Done():
	case serveErr = <-errc:
	case serveErr = <-peerErr:
		peerErr <- nil
	}

	d.logger.Info("daemon stopping")

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	err := d.server.Shutdown(shutdownCtx)
	if err != nil {
		d.logger.Warn("local API did not shut down cleanly", "err", err)
	}

	stopPeers()

	err = <-peerErr
	if err != nil {
		d.logger.Warn("peer listener did not shut down cleanly", "err", err)
	}

	<-activityDone

	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		_ = d.Close()

		return fmt.Errorf("serve: %w", serveErr)
	}

	return d.Close()
}

// Close releases everything Open acquired. It is safe to call more than
// once, and Serve calls it on the way out.
func (d *Daemon) Close() error {
	d.closeOnce.Do(func() {
		var errs []error

		if d.server != nil {
			errs = append(errs, ignoreClosed(d.server.Close()))
		}

		if d.listener != nil {
			errs = append(errs, ignoreClosed(d.listener.Close()))
			_ = os.Remove(d.cfg.SocketPath)
		}

		if d.peers != nil {
			errs = append(errs, d.peers.Close())
		}

		if d.activity != nil {
			errs = append(errs, d.activity.Close())
		}

		if d.db != nil {
			errs = append(errs, d.db.Close())
		}

		if d.lock != nil {
			errs = append(errs, d.lock.Close())
		}

		d.closeErr = errors.Join(errs...)
	})

	return d.closeErr
}

func ignoreClosed(err error) error {
	if errors.Is(err, net.ErrClosed) || errors.Is(err, http.ErrServerClosed) {
		return nil
	}

	return err
}
