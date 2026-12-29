package app

import (
	"io/fs"

	"hreader/services/book"
	"hreader/services/chat"
	"hreader/services/config"
	"hreader/services/dictionary"
	"hreader/services/syncer"
	"hreader/services/update"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func init() {
	application.RegisterEvent[syncer.WriteNotice]("sync:committed")
	application.RegisterEvent[syncer.AutomaticNotice]("sync:auto-result")
}

func Run(assets fs.FS) error {
	if _, err := update.Current(); err != nil {
		return err
	}
	if helper, err := update.RunHelper(); helper {
		return err
	}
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
	exports := &ExportService{}
	updates := newUpdateService(imports, exports)
	defer update.Shutdown(updates)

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
			application.NewService(updates),
			application.NewService(&config.PreferenceService{}),
			application.NewService(&config.PromptService{}),
			application.NewService(devices.shelf.Books),
			application.NewService(&book.AnnotationService{}),
			application.NewService(notes),
			application.NewService(&book.HighlightService{}),
			application.NewService(chats),
			application.NewService(migration),
			application.NewService(exports),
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
