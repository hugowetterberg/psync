package appui

import (
	"fmt"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// picker is a list of items, one line each, with at most one selected.
// It is used only on the UI goroutine.
type picker[T any] struct {
	List     *widget.List
	items    []T
	selected int
	line     func(T) string
	key      func(T) string
	// onSelect is called with the selected item, or with nothing when
	// the selection goes.
	onSelect func(item T, ok bool)
}

func newPicker[T any](line, key func(T) string, onSelect func(T, bool)) *picker[T] {
	p := picker[T]{selected: -1, line: line, key: key, onSelect: onSelect}

	p.List = widget.NewList(
		func() int { return len(p.items) },
		func() fyne.CanvasObject {
			l := widget.NewLabel("")
			l.Truncation = fyne.TextTruncateEllipsis

			return l
		},
		func(id widget.ListItemID, o fyne.CanvasObject) {
			if id < len(p.items) {
				o.(*widget.Label).SetText(p.line(p.items[id]))
			}
		},
	)

	p.List.OnSelected = func(id widget.ListItemID) {
		p.selected = id
		if id < len(p.items) {
			p.onSelect(p.items[id], true)
		}
	}

	p.List.OnUnselected = func(widget.ListItemID) {
		p.selected = -1

		var zero T

		p.onSelect(zero, false)
	}

	return &p
}

// set replaces the items, keeping the selection on the item with the
// same key if there still is one.
func (p *picker[T]) set(items []T) {
	var prev string

	hadSelection := p.selected >= 0 && p.selected < len(p.items)
	if hadSelection {
		prev = p.key(p.items[p.selected])
	}

	p.items = items
	p.selected = -1
	p.List.UnselectAll()
	p.List.Refresh()

	if !hadSelection {
		return
	}

	for i, it := range items {
		if p.key(it) == prev {
			p.List.Select(i)

			return
		}
	}

	var zero T

	p.onSelect(zero, false)
}

// Selected returns the selected item.
func (p *picker[T]) Selected() (T, bool) {
	if p.selected < 0 || p.selected >= len(p.items) {
		var zero T

		return zero, false
	}

	return p.items[p.selected], true
}

// Len is the number of items.
func (p *picker[T]) Len() int { return len(p.items) }

// Line is the text of an item.
func (p *picker[T]) Line(i int) string { return p.line(p.items[i]) }

// size formats a byte count.
func size(n int64) string {
	const unit = 1024

	if n < unit {
		return fmt.Sprintf("%d B", n)
	}

	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}

	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// when formats a time for a list.
func when(t time.Time) string {
	if t.IsZero() || t.Unix() == 0 {
		return "never"
	}

	return t.Local().Format("2006-01-02 15:04")
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}

	return id
}

// heading is a page's title.
func heading(text string) *widget.Label {
	l := widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	l.SizeName = theme.SizeNameHeadingText
	l.Truncation = fyne.TextTruncateEllipsis

	return l
}

// subheading is a section's title.
func subheading(text string) *widget.Label {
	l := widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	l.SizeName = theme.SizeNameSubHeadingText

	return l
}

// muted is a quiet line of text.
func muted(text string) *widget.Label {
	l := widget.NewLabel(text)
	l.Importance = widget.LowImportance

	return l
}

// wrapped is a paragraph.
func wrapped(text string) *widget.Label {
	l := widget.NewLabel(text)
	l.Wrapping = fyne.TextWrapWord

	return l
}

func bold(text string) *widget.Label {
	return widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
}

func mono(text string) *widget.Label {
	l := widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
	l.Truncation = fyne.TextTruncateEllipsis

	return l
}

// link is a quiet button that goes somewhere.
func link(text string, tapped func()) *widget.Button {
	b := widget.NewButton(text, tapped)
	b.Importance = widget.LowImportance

	return b
}

// row lays out a line of a list: what is on the left, then what is on
// the right, with the middle stretching.
func row(left []fyne.CanvasObject, right ...fyne.CanvasObject) fyne.CanvasObject {
	return container.NewBorder(nil, nil, container.NewHBox(left...), container.NewHBox(right...))
}

// fill lays out a line whose main item, such as a path, takes the room
// left by what is on the right, and is cut short if it must be.
func fill(main fyne.CanvasObject, right ...fyne.CanvasObject) fyne.CanvasObject {
	return container.NewBorder(nil, nil, nil, container.NewHBox(right...), main)
}

// section is a titled panel of rows, with a quiet note under the title.
func section(title, note string, rows ...fyne.CanvasObject) fyne.CanvasObject {
	objs := []fyne.CanvasObject{subheading(title)}
	if note != "" {
		n := wrapped(note)
		n.Importance = widget.LowImportance
		objs = append(objs, n)
	}

	for i, r := range rows {
		if i > 0 || note != "" {
			objs = append(objs, widget.NewSeparator())
		}

		objs = append(objs, r)
	}

	return panel(container.NewVBox(objs...))
}

// clock formats a time for people: the time of day today, "yesterday"
// and the time, or the date.
func clock(t, now time.Time) string {
	if t.IsZero() || t.Unix() == 0 {
		return "never"
	}

	t, now = t.Local(), now.Local()

	day := func(t time.Time) string {
		return t.Format("2006-01-02")
	}

	switch {
	case day(t) == day(now):
		return t.Format("15:04")
	case day(t) == day(now.AddDate(0, 0, -1)):
		return "yesterday " + t.Format("15:04")
	case t.Year() == now.Year():
		return t.Format("2 Jan 15:04")
	}

	return t.Format("2 Jan 2006")
}
