package main

import (
	"embed"
	_ "embed"
	"hreader/services/book"
	"hreader/services/chat"
	"hreader/services/dictionary"
	"hreader/services/update"
	"log"
	"os"
	"time"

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

	// 初始化阅读进度存储
	book.InitProgressStore()
	notes := &book.NoteService{}

	wailApp := application.New(application.Options{
		Name:        "hreader",
		Description: "A H File Reader",
		Services: []application.Service{
			application.NewService(&GreetService{}),
			application.NewService(&book.BookService{}),
			application.NewService(&book.AnnotationService{}),
			application.NewService(notes),
			application.NewService(&book.HighlightService{}),
			application.NewService(chat.NewChatService(notes)),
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

	// Create a new window with the necessary options.
	// 'Title' is the title of the window.
	// 'Mac' options tailor the window when running on macOS.
	// 'BackgroundColour' is the background colour of the window.
	// 'URL' is the URL that will be loaded into the webview.
	wailApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "H-Reader",
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 50,
			Backdrop:                application.MacBackdropTranslucent,
			TitleBar:                application.MacTitleBarHiddenInset,
		},
		// Width:            1200,
		// Height:           800,
		BackgroundColour: application.NewRGB(27, 38, 54),
		URL:              "/",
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
	err := wailApp.Run()

	// If an error occurred while running the application, log it and exit.
	if err != nil {
		log.Fatal(err)
	}
}
