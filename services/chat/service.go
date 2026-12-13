package chat

import (
	"sync"

	"hreader/llmkit"
	"hreader/services/acp/registry"
	"hreader/services/config"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type ChatService struct {
	mu        sync.Mutex
	config    *config.Config
	newClient func(llmkit.Config) (*llmkit.Client, error)
	sidebar   apiRoute
	inline    apiRoute

	streamRequests sync.Map
	pdfCalls       sync.Map
	inlineWriteMu  sync.Mutex
	inlineRequests sync.Map // Session key -> active request.

	acpMu          sync.Mutex
	acpBridgeMu    sync.Mutex
	acpReaperMu    sync.Mutex
	acpReaperStop  chan struct{}
	acpClosed      bool
	acpConnections map[string]*acpChatConnection
	acpPermissions sync.Map // Permission ID -> pending permission
	acpBridge      *pdfMCPBridge
	acpBridgeCmd   string
	acpBridgeArgs  []string
	acpRegistryMu  sync.Mutex
	acpRegistry    *registry.Store
	acpInstalls    sync.Map // Registry ID -> install context cancel function.
	acpStatusMu    sync.Mutex
	acpStatus      map[string]acpRuntimeStatus
	acpTimeouts    acpPromptTimeouts                   // test seam; zero uses defaults
	emitEvent      func(name string, payload any) bool // test seam
}

// emit sends a Wails event, or uses the injected emitter in tests.
func (c *ChatService) emit(name string, payload any) bool {
	if c.emitEvent != nil {
		return c.emitEvent(name, payload)
	}
	app := application.Get()
	if app == nil {
		return false
	}
	return app.Event.Emit(name, payload)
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
