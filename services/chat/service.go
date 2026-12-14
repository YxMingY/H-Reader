package chat

import (
	"sync"
	"sync/atomic"

	"hreader/llmkit"
	"hreader/services/config"
)

type ChatService struct {
	mu             sync.Mutex
	config         *config.Config
	newClient      func(llmkit.Config) (*llmkit.Client, error)
	sidebar        apiRoute
	inline         apiRoute
	syncedSettings atomic.Bool

	streamRequests sync.Map
	pdfCalls       sync.Map
	inlineWriteMu  sync.Mutex
	inlineRequests sync.Map // Session key -> active request.
}

type apiRoute struct {
	id     string
	config llmkit.Config
	client *llmkit.Client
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

// MarkSyncedAPISettings makes the next model request reload its route after a
// synchronized provider change, without changing an in-progress request.
func MarkSyncedAPISettings(service *ChatService) {
	service.syncedSettings.Store(true)
}

func (c *ChatService) refreshSyncedRoutesLocked() {
	if c.syncedSettings.Swap(false) && c.config != nil {
		c.refreshAPISettingsLocked()
	}
}
