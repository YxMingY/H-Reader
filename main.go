package main

import (
	"embed"

	"log"
	"os"
	"time"

	"hreader/services/book"
	"hreader/services/chat"
	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/dictionary"
	"hreader/services/update"

	"github.com/wailsapp/wails/v3/pkg/application"
	"gopkg.in/yaml.v3"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/config.yml
var buildConfig []byte

var releaseVersion string

func appVersion() string {
	if releaseVersion != "" {
		return releaseVersion
	}
	var config struct {
		Info struct {
			Version string `yaml:"version"`
		} `yaml:"info"`
	}
	if err := yaml.Unmarshal(buildConfig, &config); err != nil {
		log.Printf("读取程序版本失败：%v", err)
	}
	return config.Info.Version
}

func init() {
	application.RegisterEvent[string]("time")
}

func main() {
	if installing, err := update.RunInstaller(os.Args[1:]); installing {
		if err != nil {
			log.Fatal(err)
		}
		return
	}

	chats := &chat.ChatService{}
	migration := newMigrationService(chats)
	defer database.Close()
	notes := &book.NoteService{}
	imports := &ImportService{chats: chats}
	defer imports.Cancel()

	wailApp := application.New(application.Options{
		Name:        "hreader",
		Description: "A H File Reader",
		Services: []application.Service{
			application.NewService(&GreetService{}),
			application.NewService(&config.PreferenceService{}),
			application.NewService(&book.BookService{}),
			application.NewService(&book.AnnotationService{}),
			application.NewService(notes),
			application.NewService(&book.HighlightService{}),
			application.NewService(chats),
			application.NewService(migration),
			application.NewService(&ExportService{}),
			application.NewService(imports),
			application.NewService(&dictionary.DictionaryService{}),
			application.NewService(update.New(appVersion(), update.PreviousInstallError())),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})

	options := application.WebviewWindowOptions{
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
	err := wailApp.Run()

	// If an error occurred while running the application, log it and exit.
	if err != nil {
		log.Fatal(err)
	}
}
