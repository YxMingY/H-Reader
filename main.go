package main

import (
	"embed"

	"log"
	"time"

	"hreader/services/book"
	"hreader/services/chat"
	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/dictionary"
	"hreader/services/syncer"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend/dist
var assets embed.FS

func init() {
	application.RegisterEvent[string]("time")
	application.RegisterEvent[syncer.WriteNotice]("sync:committed")
	application.RegisterEvent[syncer.AutomaticNotice]("sync:auto-result")
}

func main() {
	if err := runApp(); err != nil {
		log.Fatal(err)
	}
}

func runApp() error {
	chats := &chat.ChatService{}
	devices := newNetworkService(chats)
	defer closeDatabaseOnExit()
	if devices.manager != nil {
		defer devices.manager.Close()
	}
	defer devices.stopAutomaticSync()
	migration := newMigrationService(chats, func() {
		if devices.automatic != nil {
			devices.automatic.StorageReady()
		}
	})
	notes := &book.NoteService{}
	imports := &ImportService{chats: chats}
	defer imports.Cancel()

	wailApp := application.New(application.Options{
		Name: "hreader",
		OnShutdown: func() {
			if devices.manager != nil {
				devices.manager.Close()
			}
			devices.stopAutomaticSync()
			saveReadingOnExit()
		},
		Description: "A H File Reader",
		Services: []application.Service{
			application.NewService(&GreetService{}),
			application.NewService(devices),
			application.NewService(&config.PreferenceService{}),
			application.NewService(&config.PromptService{}),
			application.NewService(devices.shelf.Books),
			application.NewService(&book.AnnotationService{}),
			application.NewService(notes),
			application.NewService(&book.HighlightService{}),
			application.NewService(chats),
			application.NewService(migration),
			application.NewService(&ExportService{}),
			application.NewService(imports),
			application.NewService(&dictionary.DictionaryService{}),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})

	options := application.WebviewWindowOptions{
		EnableFileDrop:   true,
		Title:            "H-Reader",
		Mac:              application.MacWindow{InvisibleTitleBarHeight: 50, Backdrop: application.MacBackdropTranslucent, TitleBar: application.MacTitleBarHiddenInset},
		BackgroundColour: application.NewRGB(27, 38, 54),
		URL:              "/",
	}
	if migration.Status().State != "ready" {
		options.Width, options.Height = 568, 516
		options.DisableResize = true
		options.BackgroundColour = application.NewRGB(249, 250, 252)
	}
	migration.window = wailApp.Window.NewWithOptions(options)
	migration.window.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		ctx := event.Context()
		if details := ctx.DropTargetDetails(); details != nil && details.Attributes["data-import-target"] != "" {
			wailApp.Event.Emit("shelf:files-dropped", map[string]any{"files": ctx.DroppedFiles(), "target": details.Attributes["data-import-target"]})
		}
	})

	// Create a goroutine that emits an event containing the current time every second.
	// The frontend can listen to this event and update the UI accordingly.
	go func() {
		for {
			now := time.Now().Format(time.RFC1123)
			wailApp.Event.Emit("time", now)
			time.Sleep(time.Second)
		}
	}()

	// Run the application. This blocks until the application has been exited.
	return wailApp.Run()
}

func saveReadingOnExit() {
	if _, err := database.Current(); err == nil {
		if err := database.EndReading("", -1); err != nil {
			log.Print("退出时保存阅读进度失败")
		}
	}
}

func closeDatabaseOnExit() {
	// Closing the last Windows window can end the event loop without OnShutdown.
	// EndReading consumes the token only after a successful save.
	saveReadingOnExit()
	if err := database.Close(); err != nil {
		log.Print("退出时关闭数据库失败")
	}
}
