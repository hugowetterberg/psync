// Package appui is the desktop app's Fyne GUI: the main window with a view
// for each thing the design gives the app to do, the machine selector for
// managing headless peers, and the tray icon and menu. The logic lives in
// internal/app; this package only lays it out. It imports Fyne but not
// its GL driver (fyne.io/fyne/v2/app), so its tests run on Fyne's test
// driver without a display; cmd/psync-app supplies the real app.
package appui

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"github.com/hugowetterberg/psync/internal/app"
)

// callTimeout bounds every call to the daemon. Calls forwarded to a peer
// that has gone away fail rather than hang.
const callTimeout = 30 * time.Second

// view is one tab of the window.
type view interface {
	tab() *container.TabItem
	// load fetches what the view shows from s, and returns the function
	// that puts it on screen, to be run on the UI goroutine.
	load(ctx context.Context, s *app.Session) (func(), error)
}

// UI is the main window.
type UI struct {
	App     fyne.App
	Window  fyne.Window
	Backend *app.Backend
	// Confirm asks the user before approving a peer or granting admin.
	// It shows a dialog unless a test replaces it.
	Confirm app.Confirmer

	ctx context.Context //nolint:containedctx // the window's lifetime

	// do runs a function on the UI goroutine, and doWait waits for it
	// too: fyne.Do and fyne.DoAndWait, unless a test serialises them
	// with its own interaction.
	do, doWait func(func())

	wg sync.WaitGroup

	mu      sync.Mutex
	target  app.Target
	targets []app.TargetInfo

	machine *widget.Select
	message *widget.Label
	tabs    *container.AppTabs

	overview  *overviewView
	folders   *foldersView
	projects  *projectsView
	conflicts *conflictsView
	peers     *peersView
	large     *largeView
	rules     *rulesView
	trash     *trashView
	views     []view
}

// New builds the main window for the daemon behind b. ctx bounds every
// call the window makes.
func New(ctx context.Context, a fyne.App, b *app.Backend) *UI {
	u := UI{App: a, Backend: b, ctx: ctx, do: fyne.Do, doWait: fyne.DoAndWait}
	u.Confirm = u.dialogConfirm

	u.Window = a.NewWindow("psync")
	u.Window.Resize(fyne.NewSize(1000, 680))

	u.overview = newOverviewView(&u)
	u.folders = newFoldersView(&u)
	u.projects = newProjectsView(&u)
	u.conflicts = newConflictsView(&u)
	u.peers = newPeersView(&u)
	u.large = newLargeView(&u)
	u.rules = newRulesView(&u)
	u.trash = newTrashView(&u)
	u.views = []view{u.overview, u.folders, u.projects, u.conflicts, u.peers, u.large, u.rules, u.trash}

	items := make([]*container.TabItem, 0, len(u.views))
	for _, v := range u.views {
		items = append(items, v.tab())
	}

	u.tabs = container.NewAppTabs(items...)
	u.tabs.OnSelected = func(*container.TabItem) { u.Go(u.Refresh) }

	u.machine = widget.NewSelect(nil, func(label string) {
		u.selectMachine(label)
	})
	u.machine.PlaceHolder = "This machine"

	u.message = widget.NewLabel("")
	u.message.Wrapping = fyne.TextWrapWord

	refresh := widget.NewButton("Refresh", func() { u.Go(u.Refresh) })

	top := container.NewBorder(nil, nil, widget.NewLabel("Machine:"), refresh, u.machine)
	u.Window.SetContent(container.NewBorder(top, u.message, nil, nil, u.tabs))

	return &u
}

// Go runs fn off the UI goroutine. Wait waits for everything started
// with it.
func (u *UI) Go(fn func()) {
	u.wg.Add(1)

	go func() {
		defer u.wg.Done()

		fn()
	}()
}

// Wait waits until every call started with Go has finished.
func (u *UI) Wait() { u.wg.Wait() }

// Target is the machine the window manages.
func (u *UI) Target() app.Target {
	u.mu.Lock()
	defer u.mu.Unlock()

	return u.target
}

// SetTarget switches the window to another machine and reloads it.
func (u *UI) SetTarget(t app.Target) {
	u.mu.Lock()
	u.target = t
	u.mu.Unlock()

	u.Refresh()
}

// session is the session of the machine the window manages.
func (u *UI) session() *app.Session {
	return u.Backend.Session(u.Target())
}

// Show selects the tab of a view by its title.
func (u *UI) Show(title string) {
	for _, it := range u.tabs.Items {
		if it.Text == title {
			u.tabs.Select(it)
		}
	}
}

// Refresh reloads the machine list and the current tab. Call it off the
// UI goroutine.
func (u *UI) Refresh() {
	ctx, cancel := context.WithTimeout(u.ctx, callTimeout)
	defer cancel()

	targets, err := u.Backend.Targets(ctx)
	if err == nil {
		u.mu.Lock()
		u.targets = targets
		u.mu.Unlock()

		u.do(u.updateMachines)
	}

	s := u.session()

	var current view

	u.doWait(func() {
		sel := u.tabs.Selected()

		for _, v := range u.views {
			if v.tab() == sel {
				current = v
			}
		}
	})

	if current == nil {
		return
	}

	apply, verr := current.load(ctx, s)
	if verr == nil {
		u.do(apply)
	}

	if err == nil {
		err = verr
	}

	u.say(err)
}

// say shows an error under the tabs, or clears it.
func (u *UI) say(err error) {
	u.do(func() {
		u.message.SetText(app.Describe(err))
	})
}

// act runs an operation on the current machine off the UI goroutine,
// shows its error if it fails, and reloads the view either way.
func (u *UI) act(fn func(ctx context.Context, s *app.Session) error) {
	u.Go(func() {
		ctx, cancel := context.WithTimeout(u.ctx, callTimeout)
		defer cancel()

		err := fn(ctx, u.session())

		u.Refresh()

		if err != nil && !errors.Is(err, app.ErrNotConfirmed) {
			u.say(err)
		}
	})
}

func (u *UI) updateMachines() {
	u.mu.Lock()
	targets := u.targets
	target := u.target
	u.mu.Unlock()

	options := make([]string, 0, len(targets))
	selected := ""

	for _, t := range targets {
		label := machineLabel(t)
		options = append(options, label)

		if t.Target == target {
			selected = label
		}
	}

	u.machine.SetOptions(options)

	if u.machine.Selected != selected {
		// Set without the callback, which would reload.
		u.machine.Selected = selected
		u.machine.Refresh()
	}
}

func machineLabel(t app.TargetInfo) string {
	if !t.Target.Remote() {
		return t.Name
	}

	id := string(t.Target)
	if len(id) > 12 {
		id = id[:12]
	}

	label := fmt.Sprintf("%s (%s)", t.Name, id)
	if !t.Connected {
		label += ", offline"
	}

	return label
}

func (u *UI) selectMachine(label string) {
	u.mu.Lock()

	var t app.Target

	found := false

	for _, ti := range u.targets {
		if machineLabel(ti) == label {
			t = ti.Target
			found = true
		}
	}

	changed := found && t != u.target
	u.mu.Unlock()

	if changed {
		u.Go(func() { u.SetTarget(t) })
	}
}

// dialogConfirm asks with a dialog on the window. It is called off the UI
// goroutine and waits for the click.
func (u *UI) dialogConfirm(ctx context.Context, c app.Confirmation) bool {
	answer := make(chan bool, 1)

	u.do(func() {
		d := dialog.NewConfirm(c.Title, c.Message, func(ok bool) { answer <- ok }, u.Window)
		action := c.Action
		if action == "" {
			action = "Approve"
		}

		d.SetConfirmText(action)
		d.SetDismissText("Cancel")
		d.Show()
	})

	select {
	case ok := <-answer:
		return ok
	case <-ctx.Done():
		return false
	}
}
