package appui

import (
	"fmt"
	"image/color"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
)

// Keys of the sidebar's places. A folder's key is "f:" and its ID, a
// project's "p:", its folder's ID, a slash and its name.
const (
	keyHome      = "home"
	keyConflicts = "conflicts"
	keySettings  = "settings"
)

func folderKey(id string) string {
	return "f:" + id
}

func projectKey(folderID, name string) string {
	return "p:" + folderID + "/" + name
}

// parseKey splits a tree node's key into its folder ID and project name;
// the name is empty for a folder.
func parseKey(key string) (folderID, project string, ok bool) {
	switch {
	case strings.HasPrefix(key, "f:"):
		return key[2:], "", true
	case strings.HasPrefix(key, "p:"):
		folderID, project, found := strings.Cut(key[2:], "/")

		return folderID, project, found
	}

	return "", "", false
}

// sidebar is the window's navigation: Home, Conflicts while there are
// any, the parent folders with their projects, and Settings. It is used
// on the UI goroutine.
type sidebar struct {
	u   *UI
	obj fyne.CanvasObject

	home, conflicts, settings *widget.Button
	homeBadge                 *widget.Label
	conflictsRow              fyne.CanvasObject
	tree                      *widget.Tree

	snap *snapshot
	// quiet is set while the sidebar selects a node itself, so that the
	// selection does not navigate.
	quiet bool
}

func newSidebar(u *UI) *sidebar {
	n := sidebar{u: u, snap: &snapshot{}}

	n.home = navButton("Home", theme.HomeIcon(), func() { u.Show(PageHome) })
	n.conflicts = navButton("Conflicts", theme.WarningIcon(), func() { u.Show(PageConflicts) })
	n.settings = navButton("Settings", theme.SettingsIcon(), func() { u.Show(PageDevices) })

	n.homeBadge = widget.NewLabel("")
	n.homeBadge.Importance = widget.WarningImportance
	n.homeBadge.TextStyle.Bold = true

	n.conflictsRow = n.conflicts
	n.conflictsRow.Hide()

	n.tree = widget.NewTree(n.children, n.isBranch, n.createNode, n.updateNode)
	n.tree.OnSelected = func(key string) {
		if n.quiet {
			return
		}

		folderID, project, ok := parseKey(key)
		if !ok {
			return
		}

		if project == "" {
			u.ShowFolder(folderID)
		} else {
			u.ShowProject(folderID, project, false)
		}
	}

	title := widget.NewLabelWithStyle("psync", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	title.SizeName = theme.SizeNameSubHeadingText

	addFolder := widget.NewButtonWithIcon("", theme.ContentAddIcon(), func() { u.Show(PageFolders) })
	addFolder.Importance = widget.LowImportance

	folders := container.NewBorder(nil, nil, nil, addFolder, sectionLabel("Folders"))

	top := container.NewVBox(
		title,
		u.machine,
		container.NewBorder(nil, nil, nil, n.homeBadge, n.home),
		n.conflictsRow,
		folders,
	)

	bottom := container.NewVBox(widget.NewSeparator(), n.settings)

	bg := canvas.NewRectangle(theme.Color(theme.ColorNameHeaderBackground))
	n.obj = container.NewStack(bg, container.NewPadded(container.NewBorder(top, bottom, nil, nil, n.tree)))

	return &n
}

// navButton is a sidebar entry: a quiet button that is emphasised while
// its page is on screen.
func navButton(text string, icon fyne.Resource, tapped func()) *widget.Button {
	b := widget.NewButtonWithIcon(text, icon, tapped)
	b.Alignment = widget.ButtonAlignLeading
	b.Importance = widget.LowImportance

	return b
}

func sectionLabel(text string) *widget.Label {
	l := widget.NewLabelWithStyle(strings.ToUpper(text), fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	l.Importance = widget.LowImportance
	l.SizeName = theme.SizeNameCaptionText

	return l
}

// set shows a new snapshot.
func (n *sidebar) set(snap *snapshot) {
	n.snap = snap

	if c := snap.summary.GetConflicts(); c > 0 || n.u.key == keyConflicts {
		n.conflicts.SetText(fmt.Sprintf("Conflicts (%d)", c))
		n.conflictsRow.Show()
	} else {
		n.conflictsRow.Hide()
	}

	if waiting := attentionCount(snap); waiting > 0 {
		n.homeBadge.SetText(fmt.Sprint(waiting))
		n.homeBadge.Show()
	} else {
		n.homeBadge.Hide()
	}

	n.tree.Refresh()
	n.highlight(n.u.key)
}

// attentionCount is how many things Home lists as needing attention.
func attentionCount(snap *snapshot) int {
	s := snap.summary

	return int(s.GetConflicts() + s.GetPendingPeers() + s.GetPendingLargeFiles() +
		s.GetPeersNeedingUpgrade() + s.GetUnpreparedFolders())
}

// highlight marks the place on screen.
func (n *sidebar) highlight(key string) {
	for b, k := range map[*widget.Button]string{n.home: keyHome, n.conflicts: keyConflicts, n.settings: keySettings} {
		want := widget.LowImportance
		if k == key {
			want = widget.MediumImportance
		}

		if b.Importance != want {
			b.Importance = want
			b.Refresh()
		}
	}

	n.quiet = true
	defer func() { n.quiet = false }()

	folderID, project, ok := parseKey(key)
	if !ok {
		n.tree.UnselectAll()

		return
	}

	if project != "" {
		n.tree.OpenBranch(folderKey(folderID))
	}

	n.tree.Select(key)
	n.tree.ScrollTo(key)
}

func (n *sidebar) children(key string) []string {
	if key == "" {
		out := make([]string, 0, len(n.snap.report.GetFolders()))
		for _, f := range n.snap.report.GetFolders() {
			out = append(out, folderKey(f.GetFolderId()))
		}

		return out
	}

	folderID, _, _ := parseKey(key)
	projects := n.snap.folder(folderID).GetProjects()
	out := make([]string, 0, len(projects))

	for _, p := range projects {
		out = append(out, projectKey(folderID, p.GetName()))
	}

	return out
}

func (n *sidebar) isBranch(key string) bool {
	return key == "" || strings.HasPrefix(key, "f:")
}

// A node is a status dot, a name and a quiet note on the right.
func (n *sidebar) createNode(bool) fyne.CanvasObject {
	circle := canvas.NewCircle(colorIdle)
	name := widget.NewLabel("")
	name.Truncation = fyne.TextTruncateEllipsis
	note := widget.NewLabel("")
	note.Importance = widget.LowImportance

	return container.NewBorder(nil, nil,
		container.NewCenter(container.NewGridWrap(fyne.NewSize(9, 9), circle)), note, name)
}

func (n *sidebar) updateNode(key string, branch bool, o fyne.CanvasObject) {
	c := o.(*fyne.Container)
	name := c.Objects[0].(*widget.Label)
	dotBox := c.Objects[1].(*fyne.Container)
	note := c.Objects[2].(*widget.Label)
	circle := dotBox.Objects[0].(*fyne.Container).Objects[0].(*canvas.Circle)

	folderID, project, _ := parseKey(key)
	f := n.snap.folder(folderID)

	if branch {
		name.TextStyle.Bold = true
		name.SetText(folderName(f.GetPath()))
		dotBox.Hide()

		active := 0

		for _, p := range f.GetProjects() {
			if p.GetState() == localv1.ProjectState_PROJECT_STATE_ACTIVE {
				active++
			}
		}

		switch {
		case !f.GetPrepared():
			note.SetText("missing")
		case f.GetFirstScan():
			note.SetText("first scan")
		case active > 0:
			note.SetText(fmt.Sprintf("%d active", active))
		default:
			note.SetText("")
		}

		return
	}

	name.TextStyle.Bold = false
	name.SetText(project)
	dotBox.Show()

	p := n.snap.project(folderID, project)
	circle.FillColor = projectColor(n.snap, f, p)
	circle.Refresh()

	switch large := len(n.snap.largeIn(folderID, project)); {
	case p.GetOpenConflicts() > 0:
		note.SetText(plural(int(p.GetOpenConflicts()), "conflict", "conflicts"))
	case large > 0:
		note.SetText(plural(large, "file", "files"))
	default:
		note.SetText("")
	}
}

// folderName is how a parent folder is called: its directory's name.
func folderName(path string) string {
	if path == "" {
		return "folder"
	}

	return filepath.Base(path)
}

// projectColor is a project's status dot: red with conflicts, amber with
// large files waiting, blue while a peer catches up, grey when not
// synced, green otherwise.
func projectColor(snap *snapshot, f *localv1.FolderStatus, p *localv1.ProjectStatus) color.Color {
	switch {
	case p.GetOpenConflicts() > 0:
		return colorBad
	case len(snap.largeIn(f.GetFolderId(), p.GetName())) > 0:
		return colorWarn
	case !f.GetPrepared(), p.GetState() == localv1.ProjectState_PROJECT_STATE_OPTED_OUT:
		return colorIdle
	}

	for _, pp := range p.GetPeers() {
		switch pp.GetState() {
		case localv1.ProjectPeerState_PROJECT_PEER_STATE_SYNCING, localv1.ProjectPeerState_PROJECT_PEER_STATE_FIRST_SCAN:
			return colorAccent
		case localv1.ProjectPeerState_PROJECT_PEER_STATE_UNSPECIFIED,
			localv1.ProjectPeerState_PROJECT_PEER_STATE_OFFLINE,
			localv1.ProjectPeerState_PROJECT_PEER_STATE_NOT_SHARING,
			localv1.ProjectPeerState_PROJECT_PEER_STATE_IN_SYNC:
		}
	}

	return colorGood
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}

	return fmt.Sprintf("%d %s", n, many)
}
