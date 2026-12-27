package app

import (
	"log"

	"hreader/services/database"
)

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
