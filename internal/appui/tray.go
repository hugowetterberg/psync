package appui

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"github.com/hugowetterberg/psync/internal/app"
)

// trayColors are the tray icon's colours by state: green when synced,
// blue while syncing, red for conflicts, grey when the daemon is down.
var trayColors = map[app.TrayState]string{
	app.TraySynced:    "#2e9e48",
	app.TraySyncing:   "#2f6fd6",
	app.TrayConflicts: "#d03030",
	app.TrayOffline:   "#8a8a8a",
}

// TrayIcon is the tray icon for a state: two arrows chasing each other
// round a disc of the state's colour.
func TrayIcon(s app.TrayState) fyne.Resource {
	c, ok := trayColors[s]
	if !ok {
		c = trayColors[app.TrayOffline]
	}

	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64">`+
		`<circle cx="32" cy="32" r="30" fill="%s"/>`+
		`<path d="M18 30a14 14 0 0 1 24-9l4-4v12H34l4-4a9 9 0 0 0-15 5z" fill="#fff"/>`+
		`<path d="M46 34a14 14 0 0 1-24 9l-4 4V35h12l-4 4a9 9 0 0 0 15-5z" fill="#fff"/>`+
		`</svg>`, c)

	return fyne.NewStaticResource("psync-"+s.String()+".svg", []byte(svg))
}

// TrayMenu is the tray's menu for a state. Open shows the main window,
// optionally on a tab. Fyne adds Quit itself.
func TrayMenu(t app.Tray, open func(tab string)) *fyne.Menu {
	title := fyne.NewMenuItem(t.Title(), func() { open("") })

	items := []*fyne.MenuItem{title}

	for _, line := range t.Lines() {
		tab := ""

		switch {
		case strings.Contains(line, "conflict"):
			tab = TabConflicts
		case strings.Contains(line, "pairing request"), strings.Contains(line, "upgrade"):
			tab = TabPeers
		case strings.Contains(line, "large file"):
			tab = TabLarge
		case strings.Contains(line, "syncing"), strings.Contains(line, "folder"):
			tab = TabProjects
		}

		items = append(items, fyne.NewMenuItem(line, func() { open(tab) }))
	}

	items = append(items, fyne.NewMenuItemSeparator(), fyne.NewMenuItem("Open psync", func() { open("") }))

	return fyne.NewMenu("psync", items...)
}
