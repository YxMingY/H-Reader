package app

import (
	"strconv"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/w32"
)

func bindWindowTheme(app *application.App, window *application.WebviewWindow) {
	app.Event.On("reader:window-theme", func(event *application.CustomEvent) {
		data, ok := event.Data.(map[string]any)
		if !ok {
			return
		}
		dark, ok := data["dark"].(bool)
		if !ok {
			return
		}
		background, text := captionColor(data["background"]), captionColor(data["text"])
		application.InvokeAsync(func() {
			hwnd := uintptr(window.NativeWindow())
			if hwnd == 0 || !w32.SupportsThemes() || w32.IsCurrentlyHighContrastMode() {
				return
			}
			w32.SetTheme(hwnd, dark)
			// Windows 11 supports explicit caption colors even with a light system theme.
			// Older DWM versions ignore these attributes and use immersive mode above.
			w32.SetTitleBarColour(hwnd, background)
			w32.SetTitleTextColour(hwnd, text)
		})
	})
}

func captionColor(value any) uint32 {
	const systemDefault = 0xffffffff
	hex, ok := value.(string)
	if !ok || len(hex) != 7 || hex[0] != '#' {
		return systemDefault
	}
	rgb, err := strconv.ParseUint(hex[1:], 16, 24)
	if err != nil {
		return systemDefault
	}
	return w32.RGB(byte(rgb>>16), byte(rgb>>8), byte(rgb))
}
