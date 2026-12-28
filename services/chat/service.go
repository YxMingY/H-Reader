package chat

import (
	"sync"

	"hreader/llmkit"
	"hreader/services/book"
	"hreader/services/config"
)

type ChatService struct {
	Remote    *RemoteBridge
	Books     *book.BookService
	mu        sync.Mutex
	config    *config.Config
	newClient func(llmkit.Config) (*llmkit.Client, error)
	sidebar   apiRoute

	// Sidebar turns hold mu through persistence. PDF threads only need a
	// snapshot of their route, never the sidebar session lock.
	inlineRouteMu sync.RWMutex
	inline        apiRoute

	streamRequests sync.Map
	pdfCalls       sync.Map
	inlineWriteMu  sync.Mutex
	inlineRequests sync.Map // Session key -> active request.
}

type apiRoute struct {
	input, output int
	id            string
	config        llmkit.Config
	client        *llmkit.Client
}

func NewChatService() *ChatService { return newChatService(config.GetConfig(), llmkit.NewClient) }

func newChatService(cfg *config.Config, newClient func(llmkit.Config) (*llmkit.Client, error)) *ChatService {
	service := &ChatService{config: cfg, newClient: newClient}
	service.applyAPISettingsLocked(cfg.ReadAPISettings())
	return service
}

// InitializeAfterStorage attaches the real configuration only once the
// startup worker has finished. Registering Wails services must not migrate data.
func InitializeAfterStorage(service *ChatService) error {
	cfg := config.GetConfig()
	if _, err := cfg.ReadLibrarySettings(); err != nil {
		config.InvalidateConfigCache()
		return err
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	service.config = cfg
	service.newClient = llmkit.NewClient
	service.applyAPISettingsLocked(cfg.ReadAPISettings())
	return nil
}

// ApplySyncedAPI swaps both routes before the desktop reads the new settings.
// In-flight calls keep their existing client.
func ApplySyncedAPI(service *ChatService) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.config == nil {
		return nil
	}
	if err := service.config.ReloadSyncedAPI(); err != nil {
		return err
	}
	service.refreshAPISettingsLocked()
	return nil
}
