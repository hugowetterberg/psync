package appui

import (
	"context"
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
	"github.com/hugowetterberg/psync/internal/app"
	localv1 "github.com/hugowetterberg/psync/internal/gen/psync/local/v1"
)

// Rule kinds as the rules panel offers them.
const (
	kindIgnore  = "Ignore"
	kindDemote  = "Poll instead of watch"
	kindApprove = "Approve large files"
)

var kindLabels = map[localv1.RuleKind]string{
	localv1.RuleKind_RULE_KIND_IGNORE:  kindIgnore,
	localv1.RuleKind_RULE_KIND_DEMOTE:  kindDemote,
	localv1.RuleKind_RULE_KIND_APPROVE: kindApprove,
}

// kindGroups are the headings rules are grouped under, in order.
var kindGroups = []struct {
	kind  localv1.RuleKind
	title string
}{
	{localv1.RuleKind_RULE_KIND_IGNORE, "Ignored"},
	{localv1.RuleKind_RULE_KIND_DEMOTE, "Polled instead of watched"},
	{localv1.RuleKind_RULE_KIND_APPROVE, "Approved large files"},
}

// rulesPanel shows and edits the rules of one scope, global, a parent
// folder or a project, which the page it sits on decides; the rules the
// scope inherits are listed under it, folded. It is used on the UI
// goroutine apart from load.
type rulesPanel struct {
	u   *UI
	obj fyne.CanvasObject

	tier              localv1.RuleTier
	folderID, project string

	title     *widget.Label
	pattern   *widget.Entry
	kind      *widget.Select
	add       *widget.Button
	own       *fyne.Container
	inherited *fyne.Container
	accordion *widget.Accordion

	// rules are the scope's own rules on screen.
	rules []*localv1.Rule
}

func newRulesPanel(u *UI, tier localv1.RuleTier) *rulesPanel {
	r := rulesPanel{
		u: u, tier: tier, title: subheading("Rules"), pattern: widget.NewEntry(),
		own: container.NewVBox(), inherited: container.NewVBox(), accordion: widget.NewAccordion(),
	}
	r.pattern.SetPlaceHolder("Pattern, like /build or *.log")
	r.pattern.OnSubmitted = func(string) { r.addRule() }

	kinds := []string{kindIgnore, kindDemote}
	if tier == localv1.RuleTier_RULE_TIER_PROJECT {
		kinds = append(kinds, kindApprove)
	}

	r.kind = widget.NewSelect(kinds, nil)
	r.kind.SetSelected(kindIgnore)

	r.add = widget.NewButton("Add", r.addRule)
	r.add.Importance = widget.HighImportance

	form := container.NewBorder(nil, nil, nil, container.NewHBox(r.kind, r.add), r.pattern)

	r.obj = container.NewVBox(
		panel(container.NewVBox(r.title, form, r.own)),
		r.inherited,
	)

	return &r
}

// setScope points the panel at a folder or a project.
func (r *rulesPanel) setScope(folderID, project string) {
	r.folderID, r.project = folderID, project
}

func (r *rulesPanel) scope() *localv1.RuleScope {
	return &localv1.RuleScope{Tier: r.tier, Folder: r.folderID, Project: r.project}
}

func (r *rulesPanel) addRule() {
	kind := lookup(kindLabels, r.kind.Selected)
	scope := r.scope()
	pattern := strings.TrimSpace(r.pattern.Text)

	r.u.act(func(ctx context.Context, s *app.Session) error {
		rule, err := s.AddRule(ctx, kind, scope, pattern)
		if err != nil {
			return err //nolint:wrapcheck // described by app.Describe
		}

		r.u.do(func() { r.pattern.SetText("") })
		r.u.ruleChanged(ctx, s, rule.GetId(), fmt.Sprintf("Added %s: %s", strings.ToLower(kindLabels[kind]), pattern))

		return nil
	})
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

// inScope reports whether a rule belongs to a tier, folder and project.
func inScope(rule *localv1.Rule, tier localv1.RuleTier, folderID, project string) bool {
	if rule.GetTier() != tier {
		return false
	}

	switch tier {
	case localv1.RuleTier_RULE_TIER_PARENT:
		return rule.GetFolderId() == folderID
	case localv1.RuleTier_RULE_TIER_PROJECT:
		return rule.GetFolderId() == folderID && rule.GetProject() == project
	case localv1.RuleTier_RULE_TIER_GLOBAL, localv1.RuleTier_RULE_TIER_UNSPECIFIED:
	}

	return true
}

func (r *rulesPanel) load(ctx context.Context, s *app.Session, snap *snapshot) (func(), error) {
	all, err := s.Rules(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // described by app.Describe
	}

	return func() { r.set(all, snap) }, nil
}

// Patterns lists the patterns of the scope's own rules, for tests.
func (r *rulesPanel) Patterns() []string {
	out := make([]string, 0, len(r.rules))
	for _, rule := range r.rules {
		out = append(out, rule.GetPattern())
	}

	return out
}

func (r *rulesPanel) set(all []*localv1.Rule, snap *snapshot) {
	switch r.tier {
	case localv1.RuleTier_RULE_TIER_PROJECT:
		r.title.SetText("Rules for " + r.project)
	case localv1.RuleTier_RULE_TIER_PARENT:
		r.title.SetText("Rules for every project in " + folderName(snap.folder(r.folderID).GetPath()))
	case localv1.RuleTier_RULE_TIER_GLOBAL, localv1.RuleTier_RULE_TIER_UNSPECIFIED:
		r.title.SetText("Rules for every folder")
	}

	r.rules = nil

	for _, rule := range all {
		if inScope(rule, r.tier, r.folderID, r.project) {
			r.rules = append(r.rules, rule)
		}
	}

	names := snap.names()

	r.own.Objects = nil

	for _, g := range kindGroups {
		var rows []fyne.CanvasObject

		for _, rule := range r.rules {
			if rule.GetKind() == g.kind {
				rows = append(rows, r.ruleRow(rule, names, snap, true))
			}
		}

		if len(rows) == 0 {
			continue
		}

		r.own.Add(sectionLabel(g.title))
		r.own.Objects = append(r.own.Objects, rows...)
	}

	if len(r.rules) == 0 {
		r.own.Add(muted("No rules here yet."))
	}

	r.own.Refresh()
	r.setInherited(all, names, snap)
}

// setInherited lists the wider scopes' rules, folded, each with a way to
// where they are edited.
func (r *rulesPanel) setInherited(all []*localv1.Rule, names map[string]string, snap *snapshot) {
	type wider struct {
		tier  localv1.RuleTier
		title func(n int) string
		edit  string
		goTo  func()
	}

	var scopes []wider

	if r.tier == localv1.RuleTier_RULE_TIER_PROJECT {
		folderID := r.folderID
		name := folderName(snap.folder(folderID).GetPath())

		scopes = append(scopes, wider{
			tier:  localv1.RuleTier_RULE_TIER_PARENT,
			title: func(n int) string { return plural(n, "rule", "rules") + " from the " + name + " folder" },
			edit:  "Edit in folder",
			goTo:  func() { r.u.ShowFolder(folderID) },
		})
	}

	if r.tier != localv1.RuleTier_RULE_TIER_GLOBAL {
		scopes = append(scopes, wider{
			tier:  localv1.RuleTier_RULE_TIER_GLOBAL,
			title: func(n int) string { return plural(n, "global rule", "global rules") },
			edit:  "Edit in Settings",
			goTo:  func() { r.u.Show(PageGlobalRules) },
		})
	}

	open := map[string]bool{}
	for _, it := range r.accordion.Items {
		open[it.Title] = it.Open
	}

	var items []*widget.AccordionItem

	for _, w := range scopes {
		var rows []fyne.CanvasObject

		for _, rule := range all {
			if inScope(rule, w.tier, r.folderID, r.project) {
				rows = append(rows, r.ruleRow(rule, names, snap, false))
			}
		}

		if len(rows) == 0 {
			continue
		}

		rows = append(rows, link(w.edit, w.goTo))

		title := w.title(len(rows) - 1)
		item := widget.NewAccordionItem(title, container.NewVBox(rows...))
		item.Open = open[title]
		items = append(items, item)
	}

	// A new accordion each time: Fyne's does not take its items being
	// replaced.
	r.accordion = widget.NewAccordion(items...)
	r.accordion.MultiOpen = true

	r.inherited.Objects = nil
	if len(items) > 0 {
		r.inherited.Objects = []fyne.CanvasObject{panel(r.accordion)}
	}

	r.inherited.Refresh()
}

// ruleRow is one rule: its pattern, who changed it last and when, and,
// for the scope's own rules, a menu to edit or delete it.
func (r *rulesPanel) ruleRow(rule *localv1.Rule, names map[string]string, snap *snapshot, own bool) fyne.CanvasObject {
	who := actorName(rule.GetModifiedBy(), names)
	note := muted(who + " · " + clock(rule.GetModified().AsTime(), snap.now))

	if !own {
		return fill(mono(rule.GetPattern()), muted(strings.ToLower(kindLabels[rule.GetKind()])), note)
	}

	var more *widget.Button

	more = widget.NewButtonWithIcon("", theme.MoreHorizontalIcon(), func() {
		menu := fyne.NewMenu("",
			fyne.NewMenuItem("Edit…", func() { r.editRule(rule) }),
			fyne.NewMenuItem("Delete", func() { r.deleteRule(rule) }),
		)
		widget.ShowPopUpMenuAtRelativePosition(menu, r.u.Window.Canvas(), fyne.NewPos(0, more.Size().Height), more)
	})
	more.Importance = widget.LowImportance

	return fill(mono(rule.GetPattern()), note, more)
}

func (r *rulesPanel) editRule(rule *localv1.Rule) {
	entry := widget.NewEntry()
	entry.SetText(rule.GetPattern())

	dialog.ShowForm("Edit rule", "Save", "Cancel",
		[]*widget.FormItem{widget.NewFormItem("Pattern", entry)},
		func(ok bool) {
			if !ok {
				return
			}

			pattern := entry.Text

			r.u.act(func(ctx context.Context, s *app.Session) error {
				_, err := s.EditRule(ctx, rule.GetId(), pattern)
				if err != nil {
					return err //nolint:wrapcheck // described by app.Describe
				}

				r.u.ruleChanged(ctx, s, rule.GetId(), "Changed the rule to "+pattern)

				return nil
			})
		}, r.u.Window)
}

func (r *rulesPanel) deleteRule(rule *localv1.Rule) {
	r.u.act(func(ctx context.Context, s *app.Session) error {
		err := s.DeleteRule(ctx, rule.GetId())
		if err != nil {
			return err //nolint:wrapcheck // described by app.Describe
		}

		r.u.ruleChanged(ctx, s, rule.GetId(), "Deleted the rule "+rule.GetPattern())

		return nil
	})
}

// actorName names who made a change: "you" for this app, the CLI or MCP
// by name, and a peer by its name.
func actorName(actor string, names map[string]string) string {
	switch actor {
	case "":
		return "unknown"
	case app.Actor:
		return "you"
	case "cli":
		return "the CLI"
	case "mcp":
		return "MCP"
	}

	if n, ok := names[actor]; ok {
		return n
	}

	return shortID(actor)
}
