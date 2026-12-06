package appui

import (
	"context"
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
	"github.com/hugowetterberg/psync/internal/app"
	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
)

// --- Large-file approvals ---------------------------------------------

type largeView struct {
	u       *UI
	item    *container.TabItem
	list    *picker[*localv1.PendingLargeFile]
	limit   *widget.Label
	pattern *widget.Entry
	exact   *widget.Button
	byPat   *widget.Button
}

func newLargeView(u *UI) *largeView {
	v := largeView{u: u, limit: widget.NewLabel(""), pattern: widget.NewEntry()}
	v.limit.Wrapping = fyne.TextWrapWord
	v.pattern.SetPlaceHolder("Pattern in the selected file's project, such as data/*.parquet")

	v.list = newPicker(func(f *localv1.PendingLargeFile) string {
		return fmt.Sprintf("%s/%s — %s", f.GetProject(), f.GetPath(), size(f.GetSize()))
	}, func(f *localv1.PendingLargeFile) string {
		return f.GetFolderId() + "/" + f.GetProject() + "/" + f.GetPath()
	}, func(_ *localv1.PendingLargeFile, ok bool) {
		enable(v.exact, ok)
		enable(v.byPat, ok)
	})

	v.exact = widget.NewButton("Approve this file", func() {
		f, ok := v.list.Selected()
		if !ok {
			return
		}

		u.act(func(ctx context.Context, s *app.Session) error {
			_, err := s.ApproveLargeFile(ctx, f)

			return err //nolint:wrapcheck // described by app.Describe
		})
	})

	v.byPat = widget.NewButton("Approve pattern", func() {
		f, ok := v.list.Selected()
		pattern := strings.TrimSpace(v.pattern.Text)

		if !ok || pattern == "" {
			return
		}

		u.act(func(ctx context.Context, s *app.Session) error {
			_, err := s.ApproveLargeFiles(ctx, f.GetFolderId(), f.GetProject(), pattern)
			if err == nil {
				v.u.do(func() { v.pattern.SetText("") })
			}

			return err //nolint:wrapcheck // described by app.Describe
		})
	})

	v.exact.Disable()
	v.byPat.Disable()

	bottom := container.NewVBox(
		container.NewHBox(v.exact),
		container.NewBorder(nil, nil, nil, v.byPat, v.pattern),
	)

	v.item = container.NewTabItem(TabLarge, container.NewBorder(v.limit, bottom, nil, nil, v.list.List))

	return &v
}

func (v *largeView) tab() *container.TabItem { return v.item }

func (v *largeView) load(ctx context.Context, s *app.Session) (func(), error) {
	files, limit, err := s.PendingLargeFiles(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // described by app.Describe
	}

	return func() {
		v.limit.SetText(fmt.Sprintf("Files over %s are synced only once approved. "+
			"An approval also covers later versions, and new files that match.", size(limit)))
		v.list.set(files)
	}, nil
}

// --- Rules and their history ------------------------------------------

type rulesView struct {
	u    *UI
	item *container.TabItem
	list *picker[*localv1.Rule]
	hist *picker[*localv1.RuleChange]

	kind, tier      *widget.Select
	folder, project *widget.Entry
	pattern         *widget.Entry
	edit            *widget.Entry
	save, del, undo *widget.Button
}

var (
	kindNames = map[localv1.RuleKind]string{
		localv1.RuleKind_RULE_KIND_IGNORE:  "ignore",
		localv1.RuleKind_RULE_KIND_DEMOTE:  "demote",
		localv1.RuleKind_RULE_KIND_APPROVE: "approve",
	}
	tierNames = map[localv1.RuleTier]string{
		localv1.RuleTier_RULE_TIER_GLOBAL:  "global",
		localv1.RuleTier_RULE_TIER_PARENT:  "parent folder",
		localv1.RuleTier_RULE_TIER_PROJECT: "project",
	}
	actionNames = map[localv1.RuleAction]string{
		localv1.RuleAction_RULE_ACTION_ADD:    "added",
		localv1.RuleAction_RULE_ACTION_EDIT:   "edited",
		localv1.RuleAction_RULE_ACTION_DELETE: "deleted",
		localv1.RuleAction_RULE_ACTION_UNDO:   "undid",
	}
)

func ruleScope(tier localv1.RuleTier, folderID, project string) string {
	switch tier {
	case localv1.RuleTier_RULE_TIER_PARENT:
		return folderID
	case localv1.RuleTier_RULE_TIER_PROJECT:
		return folderID + "/" + project
	case localv1.RuleTier_RULE_TIER_GLOBAL, localv1.RuleTier_RULE_TIER_UNSPECIFIED:
	}

	return "global"
}

func newRulesView(u *UI) *rulesView {
	v := rulesView{u: u}

	v.list = newPicker(func(r *localv1.Rule) string {
		return fmt.Sprintf("%-7s %s  %s", kindNames[r.GetKind()],
			ruleScope(r.GetTier(), r.GetFolderId(), r.GetProject()), r.GetPattern())
	}, (*localv1.Rule).GetId, func(r *localv1.Rule, ok bool) {
		if ok {
			v.edit.SetText(r.GetPattern())
		} else {
			v.edit.SetText("")
		}

		enable(v.save, ok)
		enable(v.del, ok)
	})

	v.hist = newPicker(func(c *localv1.RuleChange) string {
		snap := c.GetAfter()
		if snap == nil {
			snap = c.GetBefore()
		}

		who := c.GetActor()
		if c.GetFromPeer() {
			who = "peer " + shortID(c.GetActor())
		}

		line := fmt.Sprintf("%s  %s %s %s %q", when(c.GetAt().AsTime()), who,
			actionNames[c.GetAction()], kindNames[snap.GetKind()], snap.GetPattern())
		if c.GetUndoneBy() != 0 {
			line += " (undone)"
		}

		return line
	}, func(c *localv1.RuleChange) string { return fmt.Sprint(c.GetId()) },
		func(c *localv1.RuleChange, ok bool) { enable(v.undo, ok && app.Undoable(c)) })

	v.kind = widget.NewSelect([]string{"ignore", "demote", "approve"}, nil)
	v.kind.SetSelected("ignore")
	v.tier = widget.NewSelect([]string{"global", "parent folder", "project"}, nil)
	v.tier.SetSelected("global")
	v.folder = widget.NewEntry()
	v.folder.SetPlaceHolder("parent folder ID or path")
	v.project = widget.NewEntry()
	v.project.SetPlaceHolder("project")
	v.pattern = widget.NewEntry()
	v.pattern.SetPlaceHolder("gitignore-syntax pattern")

	add := widget.NewButton("Add rule", func() {
		kind, tier := lookup(kindNames, v.kind.Selected), lookup(tierNames, v.tier.Selected)
		scope := &localv1.RuleScope{Tier: tier, Folder: v.folder.Text, Project: v.project.Text}
		pattern := v.pattern.Text

		u.act(func(ctx context.Context, s *app.Session) error {
			_, err := s.AddRule(ctx, kind, scope, pattern)
			if err == nil {
				v.u.do(func() { v.pattern.SetText("") })
			}

			return err //nolint:wrapcheck // described by app.Describe
		})
	})

	v.edit = widget.NewEntry()

	v.save = widget.NewButton("Save", func() {
		r, ok := v.list.Selected()
		pattern := v.edit.Text

		if !ok {
			return
		}

		u.act(func(ctx context.Context, s *app.Session) error {
			_, err := s.EditRule(ctx, r.GetId(), pattern)

			return err //nolint:wrapcheck // described by app.Describe
		})
	})

	v.del = widget.NewButton("Delete", func() {
		r, ok := v.list.Selected()
		if !ok {
			return
		}

		u.act(func(ctx context.Context, s *app.Session) error { return s.DeleteRule(ctx, r.GetId()) })
	})

	v.undo = widget.NewButton("Undo this change", func() {
		c, ok := v.hist.Selected()
		if !ok {
			return
		}

		u.act(func(ctx context.Context, s *app.Session) error {
			_, err := s.UndoRuleChange(ctx, c.GetId())

			return err //nolint:wrapcheck // described by app.Describe
		})
	})

	v.save.Disable()
	v.del.Disable()
	v.undo.Disable()

	form := container.NewVBox(
		container.NewGridWithColumns(4, v.kind, v.tier, v.folder, v.project),
		container.NewBorder(nil, nil, nil, add, v.pattern),
		container.NewBorder(nil, nil, widget.NewLabel("Selected:"), container.NewHBox(v.save, v.del), v.edit),
	)

	rules := container.NewBorder(nil, form, nil, nil, v.list.List)
	history := container.NewBorder(widget.NewLabelWithStyle("History: changes made here, over MCP and by peers",
		fyne.TextAlignLeading, fyne.TextStyle{Bold: true}), container.NewHBox(v.undo), nil, nil, v.hist.List)

	v.item = container.NewTabItem(TabRules, container.NewVSplit(rules, history))

	return &v
}

func lookup[K comparable](m map[K]string, name string) K {
	for k, n := range m {
		if n == name {
			return k
		}
	}

	var zero K

	return zero
}

func (v *rulesView) tab() *container.TabItem { return v.item }

func (v *rulesView) load(ctx context.Context, s *app.Session) (func(), error) {
	list, err := s.Rules(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // described by app.Describe
	}

	hist, err := s.RuleHistory(ctx, 200)
	if err != nil {
		return nil, err //nolint:wrapcheck // described by app.Describe
	}

	return func() {
		v.list.set(list)
		v.hist.set(hist)
	}, nil
}

// --- Trash -------------------------------------------------------------

type trashView struct {
	u       *UI
	item    *container.TabItem
	list    *picker[*localv1.TrashItem]
	restore *widget.Button
	names   map[string]string
}

func newTrashView(u *UI) *trashView {
	v := trashView{u: u}

	v.list = newPicker(func(t *localv1.TrashItem) string {
		p := t.GetProject()
		if t.GetPath() != "" {
			p += "/" + t.GetPath()
		}

		by := ""
		if t.GetPeer() != "" {
			by = " by " + nameOr(v.names[t.GetPeer()], shortID(t.GetPeer()))
		}

		return fmt.Sprintf("%s — %s%s, %s, kept until %s", p, t.GetReason(), by, when(t.GetTrashed().AsTime()),
			when(t.GetExpires().AsTime()))
	}, (*localv1.TrashItem).GetId, func(_ *localv1.TrashItem, ok bool) { enable(v.restore, ok) })

	v.restore = widget.NewButton("Restore", func() {
		t, ok := v.list.Selected()
		if !ok {
			return
		}

		u.act(func(ctx context.Context, s *app.Session) error {
			_, err := s.RestoreTrash(ctx, t.GetId())

			return err //nolint:wrapcheck // described by app.Describe
		})
	})
	v.restore.Disable()

	v.item = container.NewTabItem(TabTrash, container.NewBorder(
		widget.NewLabel("Files peers deleted or overwrote, kept for 30 days. A restored file syncs to every peer."),
		container.NewHBox(v.restore), nil, nil, v.list.List))

	return &v
}

func (v *trashView) tab() *container.TabItem { return v.item }

func (v *trashView) load(ctx context.Context, s *app.Session) (func(), error) {
	items, err := s.Trash(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // described by app.Describe
	}

	names := peerNames(ctx, s)

	return func() {
		v.names = names
		v.list.set(items)
	}, nil
}
