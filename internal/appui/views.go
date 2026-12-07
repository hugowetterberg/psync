package appui

import (
	"context"
	"fmt"
	"image/color"
	"strings"
	"sync/atomic"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
	"github.com/hugowetterberg/psync/internal/app"
	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
)

// Tab titles.
const (
	TabOverview  = "Overview"
	TabConflicts = "Conflicts"
	TabPeers     = "Peers"
	TabLarge     = "Large files"
	TabRules     = "Rules"
	TabTrash     = "Trash"
)

// --- Overview: summary, demoted directories, stale locks -------------

type overviewView struct {
	u       *UI
	item    *container.TabItem
	summary *widget.Label
	demoted *picker[app.Demoted]
	locks   *picker[*localv1.StaleLock]
}

func newOverviewView(u *UI) *overviewView {
	v := overviewView{u: u, summary: widget.NewLabel("")}
	v.summary.Wrapping = fyne.TextWrapWord

	v.demoted = newPicker(func(d app.Demoted) string {
		why := d.GetReason()

		switch d.GetReason() {
		case "rule":
			why = "rule " + d.GetRule()
		case "data-files":
			why = fmt.Sprintf("%d data files", d.GetDataFiles())
		case "watch-limit":
			why = "the inotify watch limit was reached"
		}

		return fmt.Sprintf("%s/%s/%s — %s", d.FolderPath, d.Project, d.GetPath(), why)
	}, func(d app.Demoted) string {
		return d.FolderID + "/" + d.Project + "/" + d.GetPath()
	}, func(app.Demoted, bool) {})

	v.locks = newPicker(func(l *localv1.StaleLock) string {
		return fmt.Sprintf("%s/%s/%s — since %s", l.GetFolderId(), l.GetProject(), l.GetPath(),
			when(l.GetModified().AsTime()))
	}, func(l *localv1.StaleLock) string {
		return l.GetFolderId() + "/" + l.GetProject() + "/" + l.GetPath()
	}, func(*localv1.StaleLock, bool) {})

	lists := container.NewVSplit(
		container.NewBorder(widget.NewLabelWithStyle(
			"Demoted directories: polled every 5 minutes instead of watched",
			fyne.TextAlignLeading, fyne.TextStyle{Bold: true}), nil, nil, nil, v.demoted.List),
		container.NewBorder(widget.NewLabelWithStyle(
			"Stale locks: psync never removes a lock; remove it once no git command runs",
			fyne.TextAlignLeading, fyne.TextStyle{Bold: true}), nil, nil, nil, v.locks.List),
	)

	v.item = container.NewTabItem(TabOverview, container.NewBorder(v.summary, nil, nil, nil, lists))

	return &v
}

func (v *overviewView) tab() *container.TabItem { return v.item }

func (v *overviewView) load(ctx context.Context, s *app.Session) (func(), error) {
	st, err := s.Status(ctx, true)
	if err != nil {
		return nil, err //nolint:wrapcheck // described by app.Describe
	}

	sum, err := s.Summary(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // described by app.Describe
	}

	tray := app.TrayOf(sum, nil)

	text := fmt.Sprintf("%s (%s, version %s)\n%s",
		strings.TrimPrefix(tray.Title(), "psync: "), st.Report.GetName(), st.Report.GetVersion(),
		strings.Join(tray.Lines(), " · "))

	return func() {
		v.summary.SetText(text)
		v.demoted.set(st.Demoted)
		v.locks.set(st.StaleLocks)
	}, nil
}

// --- Conflicts -------------------------------------------------------

type conflictsView struct {
	u        *UI
	item     *container.TabItem
	list     *picker[*localv1.Conflict]
	resolved *widget.Check
	// all mirrors resolved, for loading off the UI goroutine.
	all     atomic.Bool
	header  *widget.Label
	diff    *widget.TextGrid
	buttons []*widget.Button
	names   map[string]string
	detail  *localv1.GetConflictResponse
}

var (
	diffDel = &widget.CustomTextGridStyle{FGColor: color.NRGBA{R: 0xd0, G: 0x30, B: 0x30, A: 0xff}}
	diffIns = &widget.CustomTextGridStyle{FGColor: color.NRGBA{R: 0x20, G: 0xa0, B: 0x40, A: 0xff}}
)

func newConflictsView(u *UI) *conflictsView {
	v := conflictsView{u: u, header: widget.NewLabel("Select a conflict."), diff: widget.NewTextGrid()}
	v.header.Wrapping = fyne.TextWrapWord

	v.list = newPicker(func(c *localv1.Conflict) string {
		line := fmt.Sprintf("%s/%s — %s", c.GetProject(), c.GetPath(), c.GetReason())
		if c.GetResolved() {
			line += " (resolved)"
		}

		return line
	}, (*localv1.Conflict).GetId, func(c *localv1.Conflict, ok bool) {
		if !ok {
			v.show(nil)

			return
		}

		v.u.Go(func() { v.loadDetail(c.GetId()) })
	})

	v.resolved = widget.NewCheck("Show resolved", func(on bool) {
		v.all.Store(on)
		u.Go(u.Refresh)
	})

	resolve := func(label string, how localv1.ConflictResolution) *widget.Button {
		return widget.NewButton(label, func() {
			c, ok := v.list.Selected()
			if !ok {
				return
			}

			u.act(func(ctx context.Context, s *app.Session) error {
				_, err := s.ResolveConflict(ctx, c.GetId(), how)

				return err //nolint:wrapcheck // described by app.Describe
			})
		})
	}

	v.buttons = []*widget.Button{
		resolve("Keep current", localv1.ConflictResolution_CONFLICT_RESOLUTION_KEEP_CURRENT),
		resolve("Restore loser", localv1.ConflictResolution_CONFLICT_RESOLUTION_RESTORE_LOSER),
		resolve("Keep both", localv1.ConflictResolution_CONFLICT_RESOLUTION_KEEP_BOTH),
	}

	for _, b := range v.buttons {
		b.Disable()
	}

	actions := container.NewHBox(v.buttons[0], v.buttons[1], v.buttons[2])
	right := container.NewBorder(v.header, actions, nil, nil, container.NewScroll(v.diff))
	left := container.NewBorder(nil, v.resolved, nil, nil, v.list.List)

	split := container.NewHSplit(left, right)
	split.Offset = 0.35

	v.item = container.NewTabItem(TabConflicts, split)

	return &v
}

func (v *conflictsView) tab() *container.TabItem { return v.item }

func (v *conflictsView) load(ctx context.Context, s *app.Session) (func(), error) {
	list, err := s.Conflicts(ctx, v.all.Load())
	if err != nil {
		return nil, err //nolint:wrapcheck // described by app.Describe
	}

	names := peerNames(ctx, s)

	return func() {
		v.names = names
		v.list.set(list)
	}, nil
}

func peerNames(ctx context.Context, s *app.Session) map[string]string {
	names := make(map[string]string)

	peers, self, err := s.Peers(ctx)
	if err != nil {
		return names
	}

	names[self] = "this machine"

	for _, p := range peers {
		names[p.GetId()] = p.GetName()
	}

	return names
}

func (v *conflictsView) loadDetail(id string) {
	ctx, cancel := context.WithTimeout(v.u.ctx, callTimeout)
	defer cancel()

	d, err := v.u.session().Conflict(ctx, id)
	if err != nil {
		v.u.say(err)

		return
	}

	v.u.do(func() {
		if c, ok := v.list.Selected(); ok && c.GetId() == id {
			v.show(d)
		}
	})
}

func (v *conflictsView) name(id string) string {
	if n := v.names[id]; n != "" {
		return n
	}

	return shortID(id)
}

func (v *conflictsView) show(d *localv1.GetConflictResponse) {
	v.detail = d

	if d == nil {
		v.header.SetText("Select a conflict.")
		v.diff.SetText("")

		for _, b := range v.buttons {
			b.Disable()
		}

		return
	}

	c := d.GetConflict()

	v.header.SetText(fmt.Sprintf("%s\nIn place: %s, by %s\nLoser: %s, by %s%s",
		d.GetCurrentPath(),
		version(d.GetCurrent()), v.name(c.GetWinnerPeer()),
		version(d.GetLoser()), v.name(c.GetLoserPeer()),
		truncated(d.GetTruncated())))

	text := d.GetDiff()
	if text == "" {
		text = "No text diff: the versions are equal, binary, or not both files."
	}

	v.diff.SetText(strings.TrimSuffix(text, "\n"))

	for i, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
		case strings.HasPrefix(line, "-"):
			v.diff.SetRowStyle(i, diffDel)
		case strings.HasPrefix(line, "+"):
			v.diff.SetRowStyle(i, diffIns)
		}
	}

	for _, b := range v.buttons {
		if c.GetResolved() {
			b.Disable()
		} else {
			b.Enable()
		}
	}

	// Without a kept loser, only keeping the current version makes sense.
	if !c.GetStored() {
		v.buttons[1].Disable()
		v.buttons[2].Disable()
	}
}

func version(v *localv1.ConflictVersion) string {
	if !v.GetExists() {
		if v.GetKind() != "" {
			return v.GetKind() + ", not kept"
		}

		return "none"
	}

	switch v.GetKind() {
	case "symlink":
		return "symlink to " + v.GetSymlinkTarget()
	case "dir":
		return "directory"
	}

	out := fmt.Sprintf("%s, %s", v.GetKind(), size(v.GetSize()))
	if v.GetBinary() {
		out += ", binary"
	}

	return out
}

func truncated(t bool) string {
	if t {
		return "\nOnly the start of the files is compared."
	}

	return ""
}
