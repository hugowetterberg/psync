package appui

import (
	"context"
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"github.com/hugowetterberg/psync/internal/app"
	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
)

// foldersView is Settings' list of parent folders, with adding a folder
// and joining one that other machines have.
type foldersView struct {
	u    *UI
	obj  fyne.CanvasObject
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

	v.obj = split

	return &v
}

func (v *foldersView) content() fyne.CanvasObject {
	return v.obj
}

func (v *foldersView) load(ctx context.Context, s *app.Session, _ *snapshot) (func(), error) {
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
