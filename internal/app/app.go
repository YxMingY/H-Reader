package app

import (
	"io/fs"

	"hreader/services/book"
	"hreader/services/chat"
	"hreader/services/config"
	"hreader/services/dictionary"
	"hreader/services/syncer"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func init() {
	application.RegisterEvent[syncer.WriteNotice]("sync:committed")
	application.RegisterEvent[syncer.AutomaticNotice]("sync:auto-result")
}

func Run(assets fs.FS) error {
	chats := &chat.ChatService{}
	devices := newNetworkService(chats)
	chats.Books = devices.shelf.Books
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

	createWindow(wailApp, migration)
	return wailApp.Run()
}
