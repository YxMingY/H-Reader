package app

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

func createWindow(wailApp *application.App, migration *MigrationService) {
	options := application.WebviewWindowOptions{
		EnableFileDrop: true,
		// The reader controls the title bar, independently of Windows app mode.
		Windows: application.WindowsWindow{Theme: application.Light},
		Title:   "H-Reader",
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 50,
			Backdrop:                application.MacBackdropTranslucent,
			TitleBar:                application.MacTitleBarHiddenInset,
		},
		BackgroundColour: application.NewRGB(27, 38, 54),
		URL:              "/",
	}
	if migration.Status().State != "ready" {
		options.Width, options.Height = 568, 516
		options.DisableResize = true
		options.BackgroundColour = application.NewRGB(249, 250, 252)
	}
	migration.window = wailApp.Window.NewWithOptions(options)
	bindWindowTheme(wailApp, migration.window)
	migration.window.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		ctx := event.Context()
		if details := ctx.DropTargetDetails(); details != nil && details.Attributes["data-import-target"] != "" {
			wailApp.Event.Emit("shelf:files-dropped", map[string]any{
				"files":  ctx.DroppedFiles(),
				"target": details.Attributes["data-import-target"],
			})
		}
	})
}
