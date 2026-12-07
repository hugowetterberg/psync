package appui

import (
	"context"
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/hugowetterberg/psync/internal/app"
	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
)

// Tabs of the folder and project pages.
const (
	tabProjects = "Projects"
	tabRules    = "Rules"
	tabDetails  = "Details"
	tabOverview = "Overview"
	tabDeleted  = "Recently deleted"
)

// folderPage is a parent folder: its projects, the rules for all of
// them, and its ID and path.
type folderPage struct {
	u   *UI
	obj fyne.CanvasObject

	folderID string

	title, path *widget.Label
	tabs        *container.AppTabs
	projects    *fyne.Container
	rules       *rulesPanel
	details     *fyne.Container
}

func newFolderPage(u *UI) *folderPage {
	f := folderPage{
		u: u, title: heading(""), path: muted(""), projects: container.NewVBox(), details: container.NewVBox(),
		rules: newRulesPanel(u, localv1.RuleTier_RULE_TIER_PARENT),
	}

	history := widget.NewButtonWithIcon("History", theme.HistoryIcon(), func() {
		folderID := f.folderID
		u.showHistory([]historyScope{
			{label: "This folder", match: func(c *localv1.RuleChange) bool {
				return changeIn(c, localv1.RuleTier_RULE_TIER_PARENT, folderID, "")
			}},
			everything(),
		})
	})

	f.tabs = container.NewAppTabs(
		container.NewTabItem(tabProjects, container.NewVScroll(f.projects)),
		container.NewTabItem(tabRules, container.NewVScroll(f.rules.obj)),
		container.NewTabItem(tabDetails, container.NewVScroll(f.details)),
	)
	f.tabs.OnSelected = func(*container.TabItem) { u.Go(u.Refresh) }

	header := container.NewBorder(nil, nil, nil, container.NewCenter(history),
		container.NewVBox(f.title, f.path))

	f.obj = container.NewPadded(container.NewBorder(header, nil, nil, nil, f.tabs))

	return &f
}

// set points the page at a folder.
func (f *folderPage) set(folderID string) {
	if f.folderID != folderID {
		f.tabs.SelectIndex(0)
	}

	f.folderID = folderID
	f.rules.setScope(folderID, "")
}

func (f *folderPage) content() fyne.CanvasObject {
	return f.obj
}

func (f *folderPage) load(ctx context.Context, s *app.Session, snap *snapshot) (func(), error) {
	var applyRules func()

	if f.tabs.Selected().Text == tabRules {
		var err error

		applyRules, err = f.rules.load(ctx, s, snap)
		if err != nil {
			return nil, err
		}
	}

	return func() {
		f.show(snap)

		if applyRules != nil {
			applyRules()
		}
	}, nil
}

func (f *folderPage) show(snap *snapshot) {
	folder := snap.folder(f.folderID)
	if folder == nil {
		f.title.SetText("Folder not found")
		f.path.SetText("")

		return
	}

	f.title.SetText(folderName(folder.GetPath()))
	f.path.SetText(folder.GetPath())

	f.projects.Objects = nil

	if !folder.GetPrepared() {
		f.projects.Add(banner(wrapped("The folder has no .psync directory, as when its disk is not " +
			"mounted: nothing in it is scanned or synced.")))
	}

	for _, p := range folder.GetProjects() {
		name := p.GetName()

		f.projects.Add(row(
			[]fyne.CanvasObject{
				dot(projectColor(snap, folder, p)),
				link(name, func() { f.u.ShowProject(f.folderID, name, false) }),
			},
			muted(projectSummary(snap, p))))
	}

	if len(folder.GetProjects()) == 0 {
		f.projects.Add(muted("No projects yet: each directory in the folder is a project."))
	}

	f.projects.Refresh()

	id := folder.GetFolderId()

	f.details.Objects = []fyne.CanvasObject{
		panel(container.NewVBox(
			row([]fyne.CanvasObject{muted("Path")}, widget.NewLabel(folder.GetPath())),
			widget.NewSeparator(),
			row([]fyne.CanvasObject{muted("Folder ID")}, bold(id),
				widget.NewButtonWithIcon("Copy", theme.ContentCopyIcon(), func() {
					f.u.App.Clipboard().SetContent(id)
					f.u.toast("Copied the folder ID", nil)
				})),
			muted("Other machines join this folder with its ID, in Settings › Folders or with psync folder join."),
		)),
	}
	f.details.Refresh()
}

// projectSummary is a project's state in a few words: what it is doing
// and how its peers are.
func projectSummary(snap *snapshot, p *localv1.ProjectStatus) string {
	state := app.ProjectStateName(p.GetState())

	if p.GetState() == localv1.ProjectState_PROJECT_STATE_ACTIVE && p.GetLastActivity() != nil {
		state = "changed " + clock(p.GetLastActivity().AsTime(), snap.now)
	}

	behind := 0

	for _, pp := range p.GetPeers() {
		switch app.PeerSyncState(pp) {
		case "syncing", "first scan":
			behind++
		}
	}

	if behind > 0 {
		return fmt.Sprintf("%s · %s catching up", state, plural(behind, "peer", "peers"))
	}

	return state
}
