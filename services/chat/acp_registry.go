package chat

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"hreader/services/acp/registry"
	"hreader/services/config"
)

// featuredAgentIDs are the official catalog entries promoted in the UI.
var featuredAgentIDs = map[string]bool{"codex-acp": true, "opencode": true}

// ACPInstallProgress is emitted while an Agent is downloaded and activated.
type ACPInstallProgress struct {
	RegistryID string `json:"registryId"`
	Phase      string `json:"phase"`
	Percent    int    `json:"percent"`
	Message    string `json:"message,omitempty"`
}

// ACPLocalCandidateView is one discovered local launch entry.
type ACPLocalCandidateView struct {
	Kind       string   `json:"kind"`
	Source     string   `json:"source"`
	Name       string   `json:"name"`
	Executable string   `json:"executable"`
	Args       []string `json:"args"`
}

// ACPLocalView shows the best ACP and plain CLI candidates for one Agent.
type ACPLocalView struct {
	RegistryID string                 `json:"registryId,omitempty"`
	Found      bool                   `json:"found"`
	Ready      bool                   `json:"ready"`
	Message    string                 `json:"message,omitempty"`
	NextStep   string                 `json:"nextStep,omitempty"`
	ACP        *ACPLocalCandidateView `json:"acp,omitempty"`
	CLI        *ACPLocalCandidateView `json:"cli,omitempty"`
}

// ACPCatalogAgentView is one installable registry entry.
type ACPCatalogAgentView struct {
	ID                string       `json:"id"`
	Name              string       `json:"name"`
	Version           string       `json:"version"`
	Description       string       `json:"description,omitempty"`
	Repository        string       `json:"repository,omitempty"`
	Website           string       `json:"website,omitempty"`
	License           string       `json:"license,omitempty"`
	Icon              string       `json:"icon,omitempty"`
	Distribution      string       `json:"distribution"`
	DistributionLabel string       `json:"distributionLabel"`
	ChecksumAvailable bool         `json:"checksumAvailable"`
	Installable       bool         `json:"installable"`
	UnavailableReason string       `json:"unavailableReason,omitempty"`
	InstalledVersion  string       `json:"installedVersion,omitempty"`
	Installed         bool         `json:"installed"`
	InstalledReady    bool         `json:"installedReady"`
	UpdateAvailable   bool         `json:"updateAvailable"`
	Featured          bool         `json:"featured"`
	Local             ACPLocalView `json:"local"`
}

// ACPCatalogView is the platform-filtered registry listing.
type ACPCatalogView struct {
	Agents        []ACPCatalogAgentView `json:"agents"`
	Cached        bool                  `json:"cached"`
	FetchedAt     string                `json:"fetchedAt,omitempty"`
	Warning       string                `json:"warning,omitempty"`
	Platform      string                `json:"platform"`
	NodeAvailable bool                  `json:"nodeAvailable"`
	NpmAvailable  bool                  `json:"npmAvailable"`
}

func (c *ChatService) acpCatalogView(catalog registry.Catalog) ACPCatalogView {
	settings := config.ACPSettings{}
	if c.config != nil {
		settings = c.config.ReadACPSettings()
	}
	store, storeErr := c.acpRegistryStore()
	source := catalogInstallSource{store: store, err: storeErr}
	node, nodeOK := registry.FindNodeRuntime()
	platform := registry.PlatformKey()
	view := ACPCatalogView{
		Agents: make([]ACPCatalogAgentView, 0, len(catalog.Index.Agents)),
		Cached: catalog.Cached, Warning: catalog.Warning, Platform: platform,
		NodeAvailable: nodeOK, NpmAvailable: nodeOK && node.NPM != "",
	}
	if !catalog.FetchedAt.IsZero() {
		view.FetchedAt = catalog.FetchedAt.Format(time.RFC3339)
	}
	for _, agent := range catalog.Index.SortedAgents() {
		entry := ACPCatalogAgentView{
			ID: agent.ID, Name: agent.Name, Version: agent.Version,
			Description: agent.Description, Repository: agent.Repository, Website: agent.Website,
			License: agent.License, Icon: agent.Icon,
			Featured: featuredAgentIDs[agent.ID],
		}
		target, ok := agent.TargetFor(platform)
		if !ok {
			entry.Distribution = ""
			entry.DistributionLabel = "当前平台不可用"
			entry.UnavailableReason = "此 Agent 没有适用于当前平台的安装包。"
			applyCatalogInstalledState(&entry, settings, source, agent)
			if registry.SupportsLocal(agent.ID) {
				entry.Local = acpLocalView(registry.DetectLocal(agent.ID))
			}
			if !entry.Installed && !entry.Local.Found {
				continue
			}
			view.Agents = append(view.Agents, entry)
			continue
		}
		entry.Distribution = target.Kind
		entry.ChecksumAvailable = target.ChecksumAvailable()
		entry.Installable, entry.DistributionLabel, entry.UnavailableReason =
			catalogInstallState(target, view.NodeAvailable, view.NpmAvailable)
		applyCatalogInstalledState(&entry, settings, source, agent)
		if registry.SupportsLocal(agent.ID) {
			entry.Local = acpLocalView(registry.DetectLocal(agent.ID))
		}
		view.Agents = append(view.Agents, entry)
	}
	sort.SliceStable(view.Agents, func(a, b int) bool {
		if view.Agents[a].Featured != view.Agents[b].Featured {
			return view.Agents[a].Featured
		}
		return false
	})
	return view
}

type catalogInstallSource struct {
	store *registry.Store
	err   error
}

func applyCatalogInstalledState(entry *ACPCatalogAgentView, settings config.ACPSettings, source catalogInstallSource, agent registry.Agent) {
	installed, ok := settings.AgentByRegistry(agent.ID)
	if !ok {
		return
	}
	entry.Installed = true
	entry.InstalledVersion = installed.Version
	entry.UpdateAvailable = installed.Version != "" && installed.Version != agent.Version
	if source.err == nil && source.store != nil && installed.RegistryID != "" && installed.Version != "" {
		entry.InstalledReady = source.store.FilesPresent(installed.RegistryID, installed.Version)
	}
}

var catalogTargetLabels = map[string]string{
	registry.KindBinary: "原生安装包",
	registry.KindNPX:    "npm",
	registry.KindUVX:    "uvx",
}

func catalogInstallState(target registry.Target, nodeAvailable, npmAvailable bool) (bool, string, string) {
	capabilities := target.Capabilities()
	label := catalogTargetLabels[target.Kind]
	switch {
	case !capabilities.Supported:
		return false, "当前平台不可用", "此 Agent 没有适用于当前平台的安装包。"
	case !capabilities.Direct:
		return false, label, "此平台的启动命令是命令行脚本，首版暂不支持托管安装。"
	case target.Kind == registry.KindUVX:
		return false, label, "首版尚未支持 uvx 分发，可从本机安装或手动添加启动命令。"
	case capabilities.NeedsNode && !nodeAvailable:
		return false, label, "安装此 Agent 需要 Node.js，请先安装 Node.js 后重试。"
	case capabilities.NeedsNode && !npmAvailable:
		return false, label, "已找到 Node.js，但未找到 npm，请修复 Node.js 安装后重试。"
	default:
		return true, label, ""
	}
}

func acpLocalView(discovery registry.LocalDiscovery) ACPLocalView {
	view := ACPLocalView{
		RegistryID: discovery.RegistryID, Found: discovery.Found,
		Ready: discovery.Ready, Message: discovery.Message, NextStep: discovery.NextStep,
	}
	if len(discovery.ACP) > 0 {
		candidate := discovery.ACP[0]
		view.ACP = &ACPLocalCandidateView{
			Kind: candidate.Kind, Source: candidate.Source, Name: candidate.Name,
			Executable: candidate.Executable, Args: append([]string{}, candidate.Args...),
		}
	}
	if len(discovery.CLI) > 0 {
		candidate := discovery.CLI[0]
		view.CLI = &ACPLocalCandidateView{
			Kind: candidate.Kind, Source: candidate.Source, Name: candidate.Name,
			Executable: candidate.Executable, Args: append([]string{}, candidate.Args...),
		}
	}
	return view
}

type acpRegistryInstallPlan struct {
	store  *registry.Store
	agent  registry.Agent
	target registry.Target
}

func (c *ChatService) loadRegistryTarget(ctx context.Context, registryID string, refresh bool) (acpRegistryInstallPlan, error) {
	if c.config == nil {
		return acpRegistryInstallPlan{}, errors.New("配置尚未加载")
	}
	store, err := c.acpRegistryStore()
	if err != nil {
		return acpRegistryInstallPlan{}, err
	}
	loadCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	var catalog registry.Catalog
	if refresh {
		catalog, err = store.RefreshCatalog(loadCtx)
	} else {
		catalog, err = store.LoadCatalog(loadCtx)
	}
	if err != nil {
		if errors.Is(loadCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return acpRegistryInstallPlan{}, errors.New("读取 Agent 目录超时，请重试")
		}
		return acpRegistryInstallPlan{}, err
	}
	agent, ok := catalog.Index.AgentByID(registryID)
	if !ok {
		return acpRegistryInstallPlan{}, errors.New("目录中没有此 Agent，请刷新目录后重试")
	}
	target, ok := agent.TargetFor(registry.PlatformKey())
	if !ok {
		return acpRegistryInstallPlan{}, errors.New("此 Agent 没有适用于当前平台的安装包")
	}
	if !target.DirectlyLaunchable() {
		return acpRegistryInstallPlan{}, errors.New("此平台的启动命令是命令行脚本，首版暂不支持托管安装")
	}
	if target.Kind == registry.KindUVX {
		return acpRegistryInstallPlan{}, errors.New("首版尚未支持 uvx 分发，请使用本机安装或手动添加 Agent")
	}
	return acpRegistryInstallPlan{store: store, agent: agent, target: target}, nil
}

// beginACPOperation reserves the per-registry install slot before any network
// work, so cancellation also works while the catalog is loading.
func (c *ChatService) beginACPOperation(registryID string) (context.Context, func(), error) {
	if strings.TrimSpace(registryID) == "" {
		return nil, nil, errors.New("请选择要安装的 Agent")
	}
	ctx, cancel := context.WithCancel(context.Background())
	if _, loaded := c.acpInstalls.LoadOrStore(registryID, cancel); loaded {
		cancel()
		return nil, nil, errors.New("这个 Agent 正在安装或更新，请稍候")
	}
	return ctx, func() {
		c.acpInstalls.Delete(registryID)
		cancel()
	}, nil
}

func (c *ChatService) emitACPCancel(registryID string) {
	c.emit("acp_install_progress", ACPInstallProgress{
		RegistryID: registryID, Phase: "cancelled", Message: "安装已取消",
	})
}

func (c *ChatService) acpInstallCancelled(registryID string) error {
	c.emitACPCancel(registryID)
	return errors.New("安装已取消")
}

func (c *ChatService) emitACPInstallFailure(registryID string, err error) {
	c.emit("acp_install_progress", ACPInstallProgress{
		RegistryID: registryID, Phase: "failed", Message: err.Error(),
	})
}

func (c *ChatService) runRegistryInstall(ctx context.Context, plan acpRegistryInstallPlan) (registry.InstallResult, error) {
	c.emit("acp_install_progress", ACPInstallProgress{
		RegistryID: plan.agent.ID, Phase: registry.PhaseDownload,
		Message: "正在准备 " + plan.agent.Name,
	})
	result, err := plan.store.Install(ctx, plan.agent, plan.target, func(progress registry.Progress) {
		c.emit("acp_install_progress", ACPInstallProgress{
			RegistryID: plan.agent.ID, Phase: progress.Phase,
			Percent: progress.Percent, Message: progress.Message,
		})
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, registry.ErrInstallCancelled) || ctx.Err() != nil {
			return registry.InstallResult{}, c.acpInstallCancelled(plan.agent.ID)
		}
		c.emitACPInstallFailure(plan.agent.ID, err)
		return registry.InstallResult{}, err
	}
	return result, nil
}

func (c *ChatService) applyRegistryInstall(installed registry.InstallResult, existing *config.ACPAgentConfig) error {
	return c.config.UpdateACPSettings(func(settings *config.ACPSettings) error {
		index := slices.IndexFunc(settings.Agents, func(agent config.ACPAgentConfig) bool {
			return agent.AgentSource() == config.ACPAgentSourceRegistry && agent.RegistryID == installed.AgentID &&
				(existing == nil || agent.ID == existing.ID)
		})
		if index >= 0 {
			settings.Agents[index].Name = installed.Name
			settings.Agents[index].Version = installed.Version
			settings.Agents[index].Executable = ""
			settings.Agents[index].Args = nil
			return nil
		}
		if existing != nil {
			return errors.New("此 Agent 配置已不存在")
		}
		settings.Agents = append(settings.Agents, config.ACPAgentConfig{
			ID: rand.Text(), Name: installed.Name,
			Source: config.ACPAgentSourceRegistry, RegistryID: installed.AgentID,
			Version: installed.Version,
		})
		return nil
	})
}

// listRegistryCatalog loads the registry catalog, using the local cache first.
func (c *ChatService) listRegistryCatalog() (ACPCatalogView, error) {
	return c.loadRegistryCatalog(false)
}

// refreshRegistryCatalog forces a network refresh of the stable index.
func (c *ChatService) refreshRegistryCatalog() (ACPCatalogView, error) {
	return c.loadRegistryCatalog(true)
}

func (c *ChatService) loadRegistryCatalog(refresh bool) (ACPCatalogView, error) {
	store, err := c.acpRegistryStore()
	if err != nil {
		return ACPCatalogView{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	var catalog registry.Catalog
	if refresh {
		catalog, err = store.RefreshCatalog(ctx)
	} else {
		catalog, err = store.LoadCatalog(ctx)
	}
	if err != nil {
		return ACPCatalogView{}, err
	}
	return c.acpCatalogView(catalog), nil
}

func (c *ChatService) loadInstallPlan(ctx context.Context, registryID string, refresh bool) (acpRegistryInstallPlan, error) {
	plan, err := c.loadRegistryTarget(ctx, registryID, refresh)
	if err != nil {
		if ctx.Err() != nil {
			return acpRegistryInstallPlan{}, c.acpInstallCancelled(registryID)
		}
		c.emitACPInstallFailure(registryID, err)
		return acpRegistryInstallPlan{}, err
	}
	return plan, nil
}

func (c *ChatService) installFromRegistry(registryID string, existing *config.ACPAgentConfig) (ACPSettingsView, error) {
	ctx, done, err := c.beginACPOperation(registryID)
	if err != nil {
		return ACPSettingsView{}, err
	}
	defer done()

	plan, err := c.loadInstallPlan(ctx, registryID, existing != nil)
	if err != nil {
		return ACPSettingsView{}, err
	}
	message := "安装完成"
	if existing != nil {
		current, ok := c.config.ReadACPSettings().Agent(existing.ID)
		if !ok || current.AgentSource() != config.ACPAgentSourceRegistry || current.RegistryID != registryID {
			err := errors.New("此 Agent 配置已不存在")
			c.emitACPInstallFailure(registryID, err)
			return ACPSettingsView{}, err
		}
		if current.Version == plan.agent.Version {
			if _, err := plan.store.Resolve(plan.agent.ID, plan.agent.Version); err == nil {
				return c.GetACPSettings(), nil
			}
		}
		message = "更新完成"
	}
	hadPayload := plan.store.FilesPresent(plan.agent.ID, plan.agent.Version)
	installed, err := c.runRegistryInstall(ctx, plan)
	if err != nil {
		return ACPSettingsView{}, err
	}
	if err := c.applyRegistryInstall(installed, existing); err != nil {
		if !hadPayload {
			if cleanupErr := plan.store.RemoveVersion(installed.AgentID, installed.Version); cleanupErr != nil {
				err = fmt.Errorf("%w；清理新版本失败：%v", err, cleanupErr)
			}
		}
		c.emitACPInstallFailure(registryID, err)
		return ACPSettingsView{}, err
	}
	c.emit("acp_install_progress", ACPInstallProgress{
		RegistryID: registryID, Phase: "done", Percent: 100, Message: message,
	})
	return c.GetACPSettings(), nil
}

// installRegistryAgent downloads, verifies and activates one registry entry, then
// publishes the new agent configuration. Downloads never hold the chat lock.
func (c *ChatService) installRegistryAgent(registryID string) (ACPSettingsView, error) {
	return c.installFromRegistry(strings.TrimSpace(registryID), nil)
}

// updateRegistryAgent prepares a newer managed version and then switches the saved
// record. Running sessions keep their already started process.
func (c *ChatService) updateRegistryAgent(id string) (ACPSettingsView, error) {
	if c.config == nil {
		return ACPSettingsView{}, errors.New("配置尚未加载")
	}
	settings := c.config.ReadACPSettings()
	existing, ok := settings.Agent(strings.TrimSpace(id))
	if !ok {
		return ACPSettingsView{}, errors.New("此 Agent 配置已不存在")
	}
	if existing.AgentSource() != config.ACPAgentSourceRegistry {
		return ACPSettingsView{}, errors.New("只有目录安装的 Agent 可以更新")
	}
	return c.installFromRegistry(existing.RegistryID, &existing)
}

// removeRegistryAgent deletes the registration. Managed files are cleaned only for
// registry installations; custom and locally connected entries keep their
// user-owned programs untouched.
func (c *ChatService) removeRegistryAgent(id string) (ACPSettingsView, error) {
	if c.config == nil {
		return ACPSettingsView{}, errors.New("配置尚未加载")
	}
	settings := c.config.ReadACPSettings()
	agent, ok := settings.Agent(strings.TrimSpace(id))
	if !ok {
		return ACPSettingsView{}, errors.New("此 Agent 配置已不存在")
	}
	err := c.config.UpdateACPSettings(func(settings *config.ACPSettings) error {
		index := slices.IndexFunc(settings.Agents, func(existing config.ACPAgentConfig) bool {
			return existing.ID == agent.ID
		})
		if index < 0 {
			return errors.New("此 Agent 配置已不存在")
		}
		settings.Agents = append(settings.Agents[:index], settings.Agents[index+1:]...)
		if settings.DefaultAgent == agent.ID {
			settings.DefaultAgent = ""
		}
		return nil
	})
	if err != nil {
		return ACPSettingsView{}, err
	}
	c.clearACPRuntimeStatus(agent.ID)
	warning := ""
	if agent.AgentSource() == config.ACPAgentSourceRegistry {
		if store, storeErr := c.acpRegistryStore(); storeErr == nil {
			if removeErr := store.Remove(agent.RegistryID); removeErr != nil {
				warning = "登记已移除，但托管文件清理失败：" + removeErr.Error()
			}
		} else {
			warning = "登记已移除，但托管文件清理失败：" + storeErr.Error()
		}
	}
	view := c.GetACPSettings()
	view.Warning = warning
	return view, nil
}

// connectLocalAgent saves the best discovered local ACP entry as a locally
// connected agent. It never installs anything.
func (c *ChatService) connectLocalAgent(registryID string) (ACPSettingsView, error) {
	if c.config == nil {
		return ACPSettingsView{}, errors.New("配置尚未加载")
	}
	registryID = strings.TrimSpace(registryID)
	settings := c.config.ReadACPSettings()
	if installed, ok := settings.AgentByRegistry(registryID); ok {
		view := c.GetACPSettings()
		view.Warning = "已经添加了目录安装的 " + installed.Name + "，无需再连接本机版本。"
		return view, nil
	}
	discovery := registry.DetectLocal(registryID)
	if len(discovery.ACP) == 0 {
		return ACPSettingsView{}, errors.New(discovery.Message)
	}
	candidate := discovery.ACP[0]
	err := c.config.UpdateACPSettings(func(settings *config.ACPSettings) error {
		index := slices.IndexFunc(settings.Agents, func(existing config.ACPAgentConfig) bool {
			return existing.AgentSource() == config.ACPAgentSourceLocal && existing.RegistryID == registryID
		})
		if index >= 0 {
			settings.Agents[index].Name = candidate.Name
			settings.Agents[index].Executable = candidate.Executable
			settings.Agents[index].Args = append([]string{}, candidate.Args...)
			return nil
		}
		settings.Agents = append(settings.Agents, config.ACPAgentConfig{
			ID: rand.Text(), Name: candidate.Name,
			Source: config.ACPAgentSourceLocal, RegistryID: registryID,
			Executable: candidate.Executable, Args: append([]string{}, candidate.Args...),
		})
		return nil
	})
	if err != nil {
		return ACPSettingsView{}, err
	}
	return c.GetACPSettings(), nil
}

// cancelRegistryInstall stops a running install or update.
func (c *ChatService) cancelRegistryInstall(registryID string) error {
	value, ok := c.acpInstalls.Load(strings.TrimSpace(registryID))
	if !ok {
		return errors.New("没有正在进行的安装")
	}
	value.(context.CancelFunc)()
	return nil
}
