package appui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
)

// Theme is the app's look: the default theme's fonts and icons, a blue
// accent, softer corners, and a little more room. Its light variant is
// tuned; the dark one keeps Fyne's colours apart from the accent.
type Theme struct{}

var _ fyne.Theme = Theme{}

// Colours shared by the theme and the status dots.
var (
	colorAccent  = color.NRGBA{R: 0x24, G: 0x57, B: 0xd6, A: 0xff}
	colorGood    = color.NRGBA{R: 0x1f, G: 0x8a, B: 0x4c, A: 0xff}
	colorWarn    = color.NRGBA{R: 0xc2, G: 0x6a, B: 0x0a, A: 0xff}
	colorBad     = color.NRGBA{R: 0xd0, G: 0x30, B: 0x30, A: 0xff}
	colorIdle    = color.NRGBA{R: 0x9a, G: 0xa1, B: 0xab, A: 0xff}
	colorSidebar = color.NRGBA{R: 0xf4, G: 0xf5, B: 0xf7, A: 0xff}
	colorBorder  = color.NRGBA{R: 0xe4, G: 0xe6, B: 0xea, A: 0xff}
)

var lightColors = map[fyne.ThemeColorName]color.Color{
	theme.ColorNameBackground:  color.White,
	theme.ColorNameButton:      color.White,
	theme.ColorNameForeground:  color.NRGBA{R: 0x1a, G: 0x1d, B: 0x21, A: 0xff},
	theme.ColorNamePlaceHolder: color.NRGBA{R: 0x5f, G: 0x66, B: 0x70, A: 0xff},
	// Low-importance labels use it, so it is dark enough to read.
	theme.ColorNameDisabled:         color.NRGBA{R: 0x6b, G: 0x72, B: 0x80, A: 0xff},
	theme.ColorNameInputBackground:  color.White,
	theme.ColorNameInputBorder:      color.NRGBA{R: 0xd5, G: 0xd9, B: 0xde, A: 0xff},
	theme.ColorNameSeparator:        colorBorder,
	theme.ColorNameHover:            color.NRGBA{R: 0x1a, G: 0x1d, B: 0x21, A: 0x0d},
	theme.ColorNameSelection:        color.NRGBA{R: 0x24, G: 0x57, B: 0xd6, A: 0x1f},
	theme.ColorNameMenuBackground:   color.White,
	theme.ColorNameHeaderBackground: colorSidebar,
	theme.ColorNameSuccess:          colorGood,
	theme.ColorNameWarning:          colorWarn,
	theme.ColorNameError:            colorBad,
}

// Color implements fyne.Theme.
func (Theme) Color(n fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	if n == theme.ColorNamePrimary || n == theme.ColorNameFocus || n == theme.ColorNameHyperlink {
		return colorAccent
	}

	if v == theme.VariantLight {
		if c, ok := lightColors[n]; ok {
			return c
		}
	}

	return theme.DefaultTheme().Color(n, v)
}

// Font implements fyne.Theme.
func (Theme) Font(s fyne.TextStyle) fyne.Resource {
	return theme.DefaultTheme().Font(s)
}

// Icon implements fyne.Theme.
func (Theme) Icon(n fyne.ThemeIconName) fyne.Resource {
	return theme.DefaultTheme().Icon(n)
}

// Size implements fyne.Theme.
func (Theme) Size(n fyne.ThemeSizeName) float32 {
	switch n {
	case theme.SizeNameInnerPadding:
		return 10
	case theme.SizeNameInputRadius, theme.SizeNameButtonRadius:
		return 8
	case theme.SizeNameSelectionRadius:
		return 6
	case theme.SizeNameCardRadius, theme.SizeNameDialogRadius, theme.SizeNamePopupRadius,
		theme.SizeNameMenuRadius:
		return 12
	case theme.SizeNameHeadingText:
		return 22
	case theme.SizeNameSubHeadingText:
		return 16
	}

	return theme.DefaultTheme().Size(n)
}

// dot is a status dot of a colour.
func dot(c color.Color) fyne.CanvasObject {
	circle := canvas.NewCircle(c)

	return container.NewCenter(container.NewGridWrap(fyne.NewSize(9, 9), circle))
}

// panel draws a rounded, bordered box round content.
func panel(content fyne.CanvasObject) fyne.CanvasObject {
	return tinted(content, theme.Color(theme.ColorNameBackground), theme.Color(theme.ColorNameSeparator))
}

// banner is a panel tinted to ask for attention.
func banner(content fyne.CanvasObject) fyne.CanvasObject {
	return tinted(content, color.NRGBA{R: 0xc2, G: 0x6a, B: 0x0a, A: 0x1a},
		color.NRGBA{R: 0xc2, G: 0x6a, B: 0x0a, A: 0x55})
}

func tinted(content fyne.CanvasObject, fill, stroke color.Color) fyne.CanvasObject {
	bg := canvas.NewRectangle(fill)
	bg.CornerRadius = 12
	bg.StrokeColor = stroke
	bg.StrokeWidth = 1

	return container.NewStack(bg, container.NewPadded(content))
}
