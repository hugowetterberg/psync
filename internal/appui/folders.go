package appui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"github.com/hugowetterberg/psync/internal/app"
	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
)

// Tab titles of the folder views.
const (
	TabFolders  = "Folders"
	TabProjects = "Projects"
)

// --- Folders: list, add, join ------------------------------------------

type foldersView struct {
	u    *UI
	item *container.TabItem
	list *picker[*localv1.Folder]

	detail *widget.Label
	copyID *widget.Button

	addPath   *widget.Entry
	addChoose *widget.Button
	add       *widget.Button
	result    *widget.Label

	shared     *widget.Select
	lookup     *widget.Button
	sharedNote *widget.Label
	joinID     *widget.Entry
	joinPath   *widget.Entry
	joinChoose *widget.Button
	join       *widget.Button

	// The folders the last lookup found, by their line in shared, and
	// the machine the lookup was for.
	found      map[string]app.SharedFolder
	lookedUpOn app.Target
}

func newFoldersView(u *UI) *foldersView {
	v := foldersView{u: u, detail: widget.NewLabel(""), result: widget.NewLabel(""), sharedNote: widget.NewLabel("")}
	v.detail.Wrapping = fyne.TextWrapWord
	v.detail.Selectable = true
	v.result.Wrapping = fyne.TextWrapWord
	v.result.Selectable = true
	v.sharedNote.Wrapping = fyne.TextWrapWord

	v.list = newPicker(func(f *localv1.Folder) string {
		return fmt.Sprintf("%s — %s", f.GetPath(), f.GetFolderId())
	}, (*localv1.Folder).GetFolderId, func(f *localv1.Folder, ok bool) { v.show(f, ok) })

	v.copyID = widget.NewButton("Copy ID", func() {
		if f, ok := v.list.Selected(); ok {
			u.App.Clipboard().SetContent(f.GetFolderId())
		}
	})

	v.addPath = widget.NewEntry()
	v.addChoose = widget.NewButton("Choose…", func() { v.choose(v.addPath) })
	v.add = widget.NewButton("Add", func() {
		path := v.addPath.Text

		u.act(func(ctx context.Context, s *app.Session) error {
			f, err := s.AddFolder(ctx, path)
			if err != nil {
				return err //nolint:wrapcheck // described by app.Describe
			}

			u.do(func() {
				v.addPath.SetText("")
				v.result.SetText(fmt.Sprintf("Added %s as the parent folder %s. "+
					"Join it on the other machines with that ID.", f.GetPath(), f.GetFolderId()))
			})

			return nil
		})
	})

	v.shared = widget.NewSelect(nil, func(line string) {
		if f, ok := v.found[line]; ok {
			v.joinID.SetText(f.FolderID)
		}
	})
	v.shared.PlaceHolder = "Folders on other machines"

	v.lookup = widget.NewButton("Look up", func() { u.Go(v.lookUp) })

	v.joinID = widget.NewEntry()
	v.joinID.SetPlaceHolder("Folder ID, as psync folder list shows it on a machine that has it")
	v.joinPath = widget.NewEntry()
	v.joinChoose = widget.NewButton("Choose…", func() { v.choose(v.joinPath) })
	v.join = widget.NewButton("Join", func() {
		id, path := v.joinID.Text, v.joinPath.Text

		u.act(func(ctx context.Context, s *app.Session) error {
			f, err := s.JoinFolder(ctx, id, path)
			if err != nil {
				return err //nolint:wrapcheck // described by app.Describe
			}

			u.do(func() {
				v.joinID.SetText("")
				v.joinPath.SetText("")
				v.result.SetText(fmt.Sprintf("Joined the parent folder %s at %s.", f.GetFolderId(), f.GetPath()))
			})

			return nil
		})
	})

	v.show(nil, false)
	v.setRemote(false)

	add := widget.NewCard("Add a folder",
		"Make a directory a new parent folder: each directory in it is a project.",
		container.NewVBox(
			container.NewBorder(nil, nil, nil, container.NewHBox(v.addChoose, v.add), v.addPath),
		))

	join := widget.NewCard("Join a folder",
		"Make a directory this machine's copy of a folder that other machines have. "+
			"It is created if it does not exist.",
		container.NewVBox(
			container.NewBorder(nil, nil, nil, v.lookup, v.shared),
			v.sharedNote,
			v.joinID,
			container.NewBorder(nil, nil, nil, container.NewHBox(v.joinChoose, v.join), v.joinPath),
		))

	right := container.NewVBox(
		v.detail,
		container.NewHBox(v.copyID),
		add,
		join,
		v.result,
	)

	split := container.NewHSplit(v.list.List, container.NewVScroll(right))
	split.Offset = 0.4

	v.item = container.NewTabItem(TabFolders, split)

	return &v
}

func (v *foldersView) tab() *container.TabItem { return v.item }

func (v *foldersView) load(ctx context.Context, s *app.Session) (func(), error) {
	folders, err := s.Folders(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // described by app.Describe
	}

	t := s.Target()

	return func() {
		v.setRemote(t.Remote())

		// What was looked up is for another machine.
		if v.lookedUpOn != t {
			v.setFound(t, nil, "")
		}

		v.list.set(folders)

		f, ok := v.list.Selected()
		v.show(f, ok)
	}, nil
}

// setRemote adapts the view to a peer: paths are typed, since this
// machine's folder dialog shows this machine's directories.
func (v *foldersView) setRemote(remote bool) {
	hint := "Absolute path of a directory on this machine"
	if remote {
		hint = "Absolute path of a directory on the peer"
	}

	v.addPath.SetPlaceHolder(hint)
	v.joinPath.SetPlaceHolder(hint)

	enable(v.addChoose, !remote)
	enable(v.joinChoose, !remote)
}

func (v *foldersView) show(f *localv1.Folder, ok bool) {
	if !ok {
		v.detail.SetText("Select a folder to see its ID.")
		v.copyID.Disable()

		return
	}

	v.detail.SetText(fmt.Sprintf("%s\nFolder ID: %s\nThe other machines join it with this ID.",
		f.GetPath(), f.GetFolderId()))
	v.copyID.Enable()
}

// choose fills entry from the folder dialog. It is offered only for this
// machine.
func (v *foldersView) choose(entry *widget.Entry) {
	dialog.ShowFolderOpen(func(uri fyne.ListableURI, err error) {
		if err != nil {
			v.u.say(err)

			return
		}

		if uri != nil {
			entry.SetText(uri.Path())
		}
	}, v.u.Window)
}

// lookUp asks the machines this one administers for folders the current
// machine could join. Each peer logs the call in its audit log, so it is
// done on request, never on a refresh.
func (v *foldersView) lookUp() {
	ctx, cancel := context.WithTimeout(v.u.ctx, callTimeout)
	defer cancel()

	t := v.u.Target()

	found, err := v.u.Backend.JoinableFolders(ctx, t)
	if err != nil {
		v.u.say(err)

		return
	}

	note := ""
	if len(found) == 0 {
		note = "No machine this one administers has a folder to join. " +
			"Type the folder's ID; psync folder list shows it on a machine that has it."
	}

	v.u.do(func() { v.setFound(t, found, note) })
}

func (v *foldersView) setFound(t app.Target, found []app.SharedFolder, note string) {
	v.lookedUpOn = t
	v.found = make(map[string]app.SharedFolder, len(found))

	options := make([]string, 0, len(found))

	for _, f := range found {
		line := fmt.Sprintf("%s — %s on %s", f.FolderID, f.Path, f.Name)
		v.found[line] = f
		options = append(options, line)
	}

	v.shared.ClearSelected()
	v.shared.SetOptions(options)
	v.sharedNote.SetText(note)
}

// --- Projects: state, peers, opting out ---------------------------------

// projectColumns are the projects table's columns, psync status's.
var projectColumns = []struct {
	title string
	width float32
}{
	{"Folder", 180}, {"Project", 160}, {"State", 80}, {"Since", 80},
	{"Next scan", 80}, {"Peers", 260}, {"Conflicts", 70},
}

type projectsView struct {
	u     *UI
	item  *container.TabItem
	table *widget.Table

	rows     []app.Project
	now      time.Time
	selected int

	detail *widget.Label
	optOut *widget.Button
	optIn  *widget.Button
}

func newProjectsView(u *UI) *projectsView {
	v := projectsView{u: u, selected: -1, detail: widget.NewLabel("")}
	v.detail.Wrapping = fyne.TextWrapWord

	v.table = widget.NewTable(
		func() (int, int) { return len(v.rows), len(projectColumns) },
		func() fyne.CanvasObject {
			l := widget.NewLabel("")
			l.Truncation = fyne.TextTruncateEllipsis

			return l
		},
		func(id widget.TableCellID, o fyne.CanvasObject) {
			o.(*widget.Label).SetText(v.Cell(id.Row, id.Col))
		},
	)
	v.table.ShowHeaderRow = true
	v.table.CreateHeader = func() fyne.CanvasObject {
		return widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	}
	v.table.UpdateHeader = func(id widget.TableCellID, o fyne.CanvasObject) {
		if id.Col >= 0 && id.Col < len(projectColumns) {
			o.(*widget.Label).SetText(projectColumns[id.Col].title)
		}
	}

	for i, c := range projectColumns {
		v.table.SetColumnWidth(i, c.width)
	}

	v.table.OnSelected = func(id widget.TableCellID) {
		v.selected = id.Row
		v.show()
	}
	v.table.OnUnselected = func(widget.TableCellID) {
		v.selected = -1
		v.show()
	}

	v.optOut = widget.NewButton("Opt out…", func() {
		p, ok := v.Selected()
		if !ok {
			return
		}

		u.act(func(ctx context.Context, s *app.Session) error {
			return s.OptOutProject(ctx, p.FolderID, p.GetName(), u.Confirm) //nolint:wrapcheck // described by app.Describe
		})
	})

	v.optIn = widget.NewButton("Opt in", func() {
		p, ok := v.Selected()
		if !ok {
			return
		}

		u.act(func(ctx context.Context, s *app.Session) error {
			return s.OptInProject(ctx, p.FolderID, p.GetName()) //nolint:wrapcheck // described by app.Describe
		})
	})

	v.show()

	bottom := container.NewVBox(v.detail, container.NewHBox(v.optOut, v.optIn))

	v.item = container.NewTabItem(TabProjects, container.NewBorder(nil, bottom, nil, nil, v.table))

	return &v
}

func (v *projectsView) tab() *container.TabItem { return v.item }

func (v *projectsView) load(ctx context.Context, s *app.Session) (func(), error) {
	rows, err := s.Projects(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // described by app.Describe
	}

	now := time.Now()

	return func() { v.set(rows, now) }, nil
}

// set replaces the rows, keeping the selection on the same project.
func (v *projectsView) set(rows []app.Project, now time.Time) {
	prev, had := v.Selected()

	v.rows, v.now = rows, now
	v.selected = -1
	v.table.UnselectAll()

	if had {
		for i, p := range rows {
			if p.FolderID == prev.FolderID && p.GetName() == prev.GetName() {
				v.table.Select(widget.TableCellID{Row: i, Col: 0})
			}
		}
	}

	v.table.Refresh()
	v.show()
}

// Len is the number of projects listed.
func (v *projectsView) Len() int { return len(v.rows) }

// Cell is the text of a cell.
func (v *projectsView) Cell(row, col int) string {
	if row < 0 || row >= len(v.rows) {
		return ""
	}

	p := v.rows[row]

	switch col {
	case 0:
		if !p.Prepared {
			return p.FolderPath + " (not available)"
		}

		return p.FolderPath
	case 1:
		return p.GetName()
	case 2:
		return app.ProjectStateName(p.GetState())
	case 3:
		return p.Since(v.now)
	case 4:
		return p.NextScan(v.now)
	case 5:
		return nameOr(strings.Join(p.PeerStates(), ", "), "-")
	case 6:
		return fmt.Sprint(p.GetOpenConflicts())
	}

	return ""
}

// Selected returns the selected project.
func (v *projectsView) Selected() (app.Project, bool) {
	if v.selected < 0 || v.selected >= len(v.rows) {
		return app.Project{}, false
	}

	return v.rows[v.selected], true
}

func (v *projectsView) show() {
	p, ok := v.Selected()
	if !ok {
		v.detail.SetText("Select a project.")
		v.optOut.Disable()
		v.optIn.Disable()

		return
	}

	text := fmt.Sprintf("%s in %s (%s)\nPeers: %s",
		p.GetName(), p.FolderPath, p.FolderID, nameOr(strings.Join(p.PeerStates(), ", "), "none"))
	if !p.Prepared {
		text += "\nThe folder has no .psync directory, as when its disk is not mounted: " +
			"nothing in it is scanned or synced."
	}

	v.detail.SetText(text)

	enable(v.optOut, !p.OptedOut())
	enable(v.optIn, p.OptedOut())
}
