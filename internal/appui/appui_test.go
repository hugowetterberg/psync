package appui

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/hugowetterberg/psync/internal/app"
	"github.com/hugowetterberg/psync/internal/daemontest"
	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
)

func must(t testing.TB, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(20 * time.Second)

	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}

		time.Sleep(50 * time.Millisecond)
	}
}

// desk starts a workstation and a headless peer that granted it admin.
func desk(t *testing.T) (w, h *daemontest.Instance) {
	t.Helper()

	w = daemontest.Start(t, "workstation", daemontest.WithLogLevel(slog.LevelWarn))
	h = daemontest.Start(t, "headless", daemontest.WithLogLevel(slog.LevelWarn))

	daemontest.Pair(t, w, h)

	_, err := h.Client.Admin.GrantAdmin(t.Context(), &localv1.GrantAdminRequest{Id: w.ID()})
	must(t, err)

	return w, h
}

// newUI builds the window on Fyne's test driver. The test driver runs
// fyne.Do on the calling goroutine, where the real one runs it on the UI
// goroutine; the window's updates are serialised with the test's own
// interactions, which go through onUI, instead.
func newUI(t *testing.T, socket string) (*UI, func(func())) {
	t.Helper()

	a := test.NewTempApp(t)
	u := New(t.Context(), a, app.NewBackend(socket))

	var mu sync.Mutex

	onUI := func(f func()) {
		mu.Lock()
		defer mu.Unlock()

		f()
	}

	u.do, u.doWait = onUI, onUI

	return u, onUI
}

// show selects a tab and waits for it to load.
func show(u *UI, onUI func(func()), tab string) {
	onUI(func() { u.Show(tab) })
	u.Wait()
}

// tap taps a button and waits for what it started.
func tap(t *testing.T, u *UI, onUI func(func()), b *widget.Button) {
	t.Helper()

	disabled := false

	onUI(func() {
		disabled = b.Disabled()
		if !disabled {
			test.Tap(b)
		}
	})

	if disabled {
		t.Fatalf("button %q is disabled", b.Text)
	}

	u.Wait()
}

func selectLine[T any](t *testing.T, u *UI, onUI func(func()), p *picker[T], has string) {
	t.Helper()

	found := false

	onUI(func() {
		for i := range p.Len() {
			if strings.Contains(p.Line(i), has) {
				p.List.Select(i)

				found = true

				return
			}
		}
	})

	u.Wait()

	if !found {
		t.Fatalf("no line with %q", has)
	}
}

// read reads widget state on the UI goroutine.
func read[T any](onUI func(func()), f func() T) T {
	var out T

	onUI(func() { out = f() })

	return out
}

// TestWindow drives the window as a user would: approving a pairing
// request with a click, then switching to the headless peer and changing
// a rule there and undoing the change.
func TestWindow(t *testing.T) {
	w, h := desk(t)
	u, onUI := newUI(t, w.Config.SocketPath)

	var asked []app.Confirmation

	u.Confirm = func(_ context.Context, c app.Confirmation) bool {
		asked = append(asked, c)

		return true
	}

	message := func() string { return read(onUI, func() string { return u.message.Text }) }

	u.Refresh()

	if m := message(); m != "" {
		t.Fatalf("message: %s", m)
	}

	if s := read(onUI, func() string { return u.overview.summary.Text }); !strings.HasPrefix(s, "synced") {
		t.Errorf("summary = %q", s)
	}

	machines := read(onUI, func() []string { return u.machine.Options })
	if len(machines) != 2 || !strings.HasPrefix(machines[1], "headless (") {
		t.Fatalf("machines = %q", machines)
	}

	// A newcomer asks to pair with the workstation.
	c := daemontest.Start(t, "newcomer", daemontest.WithLogLevel(slog.LevelWarn))

	_, err := c.Client.Peers.AddPeer(t.Context(), &localv1.AddPeerRequest{
		Addresses: []string{w.PeerAddr()}, Id: w.ID(),
	})
	must(t, err)

	show(u, onUI, TabPeers)
	selectLine(t, u, onUI, u.peers.list, "waiting for approval here")

	if read(onUI, func() bool { return u.peers.grantAdmin.Disabled() || !u.peers.grant.Disabled() }) {
		t.Error("granting admin is not offered as it should be on this machine")
	}

	tap(t, u, onUI, u.peers.accept)

	if len(asked) != 1 || !strings.Contains(asked[0].Message, c.ID()) {
		t.Fatalf("asked %+v", asked)
	}

	res, err := w.Client.Peers.ListPeers(t.Context(), &localv1.ListPeersRequest{})
	must(t, err)

	for _, p := range res.GetPeers() {
		if p.GetId() == c.ID() && p.GetState() != localv1.PeerState_PEER_STATE_PAIRED {
			t.Errorf("newcomer is %v after accepting", p.GetState())
		}
	}

	// Now the headless peer. Its label is read again rather than taken
	// from machines: the label says ", offline" while the sync stream
	// with the peer is down, so the one read earlier may no longer be
	// offered. Wait until it shows as connected, then pick it.
	headless := ""

	for deadline := time.Now().Add(10 * time.Second); headless == ""; {
		u.Refresh()

		headless = read(onUI, func() string {
			for _, o := range u.machine.Options {
				if strings.HasPrefix(o, "headless (") && !strings.HasSuffix(o, ", offline") {
					return o
				}
			}

			return ""
		})

		if headless == "" {
			if time.Now().After(deadline) {
				t.Fatalf("headless never shows as connected: %q",
					read(onUI, func() []string { return u.machine.Options }))
			}

			time.Sleep(50 * time.Millisecond)
		}
	}

	onUI(func() { u.machine.SetSelected(headless) })
	u.Wait()

	if u.Target() != app.Target(h.ID()) {
		t.Fatalf("target = %s", u.Target())
	}

	if !read(onUI, u.peers.grantAdmin.Disabled) {
		t.Error("granting admin is offered on a peer")
	}

	show(u, onUI, TabRules)

	onUI(func() {
		u.rules.kind.SetSelected("ignore")
		u.rules.tier.SetSelected("global")
		test.Type(u.rules.pattern, "*.bak")
	})

	tap(t, u, onUI, read(onUI, func() *widget.Button { return findButton(t, u.rules.item.Content, "Add rule") }))

	rules, err := h.Client.Rules.ListRules(t.Context(), &localv1.ListRulesRequest{})
	must(t, err)

	if len(rules.GetRules()) != 1 || rules.GetRules()[0].GetPattern() != "*.bak" {
		t.Fatalf("headless rules = %v (%s)", rules.GetRules(), message())
	}

	selectLine(t, u, onUI, u.rules.hist, `app added ignore "*.bak"`)
	tap(t, u, onUI, u.rules.undo)

	rules, err = h.Client.Rules.ListRules(t.Context(), &localv1.ListRulesRequest{})
	must(t, err)

	if len(rules.GetRules()) != 0 {
		t.Errorf("headless rules after undo = %v", rules.GetRules())
	}

	if n := read(onUI, u.rules.hist.Len); n != 2 {
		t.Errorf("history has %d lines", n)
	}

	// Every other view loads from the headless peer.
	for _, tab := range []string{TabOverview, TabConflicts, TabLarge, TabTrash} {
		show(u, onUI, tab)

		if m := message(); m != "" {
			t.Errorf("%s: %s", tab, m)
		}
	}

	if s := read(onUI, func() string { return u.overview.summary.Text }); !strings.HasPrefix(s, "synced (headless") {
		t.Errorf("headless summary = %q", s)
	}
}

// TestDaemonDown: the window says the daemon is not running.
func TestDaemonDown(t *testing.T) {
	u, onUI := newUI(t, t.TempDir()+"/none.sock")

	u.Refresh()

	if m := read(onUI, func() string { return u.message.Text }); !strings.Contains(m, "not running") {
		t.Errorf("message = %q", m)
	}
}

// TestDialogConfirm: the confirmation is a dialog, and only a click
// approves.
func TestDialogConfirm(t *testing.T) {
	u, onUI := newUI(t, t.TempDir()+"/none.sock")

	onUI(func() {
		u.Window.Resize(fyne.NewSize(800, 600))
		u.Window.Show()
	})

	for _, click := range []string{"Approve", "Cancel"} {
		answer := make(chan bool, 1)

		go func() {
			answer <- u.Confirm(t.Context(), app.Confirmation{Title: "Approve peer", Message: "fingerprint ABC"})
		}()

		var b *widget.Button

		eventually(t, "the dialog shows", func() bool {
			var found bool

			onUI(func() {
				top := u.Window.Canvas().Overlays().Top()
				if top != nil {
					b = findButtonIn(top, click)
					found = b != nil
				}
			})

			return found
		})

		onUI(func() { test.Tap(b) })

		if got := <-answer; got != (click == "Approve") {
			t.Errorf("%s answered %v", click, got)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if u.Confirm(ctx, app.Confirmation{}) {
		t.Error("a cancelled confirmation approved")
	}
}

// fakeDesk records what is put in the tray.
type fakeDesk struct {
	mu   sync.Mutex
	menu *fyne.Menu
	icon fyne.Resource
}

func (d *fakeDesk) SetSystemTrayMenu(m *fyne.Menu) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.menu = m
}

func (d *fakeDesk) SetSystemTrayIcon(r fyne.Resource) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.icon = r
}

func (d *fakeDesk) SetSystemTrayWindow(fyne.Window) {}

func (d *fakeDesk) title() (string, string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.menu.Items[0].Label, d.icon.Name()
}

// TestTray: the tray's icon and menu follow the daemon, and the menu
// opens the window on the right tab.
func TestTray(t *testing.T) {
	_ = test.NewTempApp(t)
	w, _ := desk(t)

	var d fakeDesk

	opened := make(chan string, 10)
	b := app.NewBackend(w.Config.SocketPath)

	StartTray(t.Context(), &d, app.NewMonitor(b, 100*time.Millisecond),
		func(tab string) { opened <- tab }, nil)

	eventually(t, "the tray shows synced", func() bool {
		title, icon := d.title()

		return title == "psync: synced" && icon == "psync-synced.svg"
	})

	c := daemontest.Start(t, "newcomer", daemontest.WithLogLevel(slog.LevelWarn))
	_, err := c.Client.Peers.AddPeer(t.Context(), &localv1.AddPeerRequest{
		Addresses: []string{w.PeerAddr()}, Id: w.ID(),
	})
	must(t, err)

	var request *fyne.MenuItem

	eventually(t, "the tray lists the pairing request", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()

		for _, it := range d.menu.Items {
			if it.Label == "1 pairing request" {
				request = it
			}
		}

		return request != nil
	})

	request.Action()

	if tab := <-opened; tab != TabPeers {
		t.Errorf("opened %q", tab)
	}

	must(t, w.Stop())

	eventually(t, "the tray shows the daemon down", func() bool {
		title, icon := d.title()

		return title == "psync: daemon not running" && icon == "psync-offline.svg"
	})
}

func TestTrayIcons(t *testing.T) {
	seen := map[string]bool{}

	for _, s := range []app.TrayState{app.TrayOffline, app.TraySynced, app.TraySyncing, app.TrayConflicts} {
		r := TrayIcon(s)
		if seen[string(r.Content())] || !strings.HasPrefix(string(r.Content()), "<svg") {
			t.Errorf("icon for %v", s)
		}

		seen[string(r.Content())] = true
	}
}

func findButton(t *testing.T, o fyne.CanvasObject, text string) *widget.Button {
	t.Helper()

	b := findButtonIn(o, text)
	if b == nil {
		t.Fatalf("no button %q", text)
	}

	return b
}

// findButtonIn looks for a button through containers and widgets'
// renderers.
func findButtonIn(o fyne.CanvasObject, text string) *widget.Button {
	if b, ok := o.(*widget.Button); ok && b.Text == text {
		return b
	}

	var children []fyne.CanvasObject

	switch c := o.(type) {
	case *fyne.Container:
		children = c.Objects
	case *container.Split:
		children = []fyne.CanvasObject{c.Leading, c.Trailing}
	case fyne.Widget:
		children = test.WidgetRenderer(c).Objects()
	}

	for _, ch := range children {
		if b := findButtonIn(ch, text); b != nil {
			return b
		}
	}

	return nil
}
