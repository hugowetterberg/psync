package appui

import (
	"context"
	"fmt"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
	"github.com/hugowetterberg/psync/internal/app"
	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
)

// trashView lists what psync moved to the trash, with Restore: all of
// it in Settings, or one project's on the project's page.
type trashView struct {
	u       *UI
	obj     fyne.CanvasObject
	list    *picker[*localv1.TrashItem]
	restore *widget.Button

	// folderID and project narrow the list to a project when set.
	folderID, project string

	names map[string]string
	snap  *snapshot
}

func newTrashView(u *UI, note string) *trashView {
	v := trashView{u: u, names: map[string]string{}}

	v.list = newPicker(v.line, (*localv1.TrashItem).GetId, func(_ *localv1.TrashItem, ok bool) {
		enable(v.restore, ok)
	})

	v.restore = widget.NewButton("Restore", func() {
		t, ok := v.list.Selected()
		if !ok {
			return
		}

		u.act(func(ctx context.Context, s *app.Session) error {
			path, err := s.RestoreTrash(ctx, t.GetId())
			if err != nil {
				return err //nolint:wrapcheck // described by app.Describe
			}

			u.toast("Restored "+path, nil)

			return nil
		})
	})
	v.restore.Disable()

	v.obj = container.NewBorder(muted(note), container.NewHBox(v.restore), nil, nil, v.list.List)

	return &v
}

func (v *trashView) line(t *localv1.TrashItem) string {
	path := t.GetPath()
	if v.project == "" {
		path = t.GetProject()
		if t.GetPath() != "" {
			path += "/" + t.GetPath()
		}
	}

	if path == "" {
		path = "the whole project"
	}

	by := ""
	if t.GetPeer() != "" {
		by = " by " + nameOr(v.names[t.GetPeer()], shortID(t.GetPeer()))
	}

	now := time.Now()
	if v.snap != nil {
		now = v.snap.now
	}

	return fmt.Sprintf("%s — %s%s, %s · kept until %s", path, t.GetReason(), by,
		clock(t.GetTrashed().AsTime(), now), t.GetExpires().AsTime().Local().Format("2 Jan"))
}

func (v *trashView) content() fyne.CanvasObject {
	return v.obj
}

func (v *trashView) load(ctx context.Context, s *app.Session, snap *snapshot) (func(), error) {
	items, err := s.Trash(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // described by app.Describe
	}

	if v.project != "" {
		var mine []*localv1.TrashItem

		for _, t := range items {
			if t.GetFolderId() == v.folderID && t.GetProject() == v.project {
				mine = append(mine, t)
			}
		}

		items = mine
	}

	return func() {
		v.names, v.snap = snap.names(), snap
		v.list.set(items)
	}, nil
}
