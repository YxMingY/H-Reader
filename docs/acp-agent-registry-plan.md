# H-Reader 外部 Agent 目录与安装计划

计划日期 2026-12-12。适用于 `codex/acp-agent-support`。现有设置和检测问题见 [调研记录](acp-agent-setup-review.md)。

## 目标与首版范围

沿用 Zed 的使用流程。用户从官方 ACP Registry 添加 Agent，或者连接本机的 ACP 入口。随后在书架或阅读器右侧栏新建会话时选择 Agent。H-Reader 内置 Agent 仍是初始默认项，原地问继续使用内置实现。两种外部来源复用现有 ACP 会话、权限弹窗和 PDF 工具。 [Zed 外部 Agent](https://zed.dev/docs/ai/external-agents) · [Zed 的 Agent 注册实现](https://github.com/zed-industries/zed/blob/main/crates/project/src/agent_server_store.rs)

首版建议先在 Windows x64 验收 **OpenCode 的原生二进制分发**和 **Codex ACP 的 npm 分发**。目录由官方稳定索引提供，安装按钮按当前平台和已实现的分发类型开放。托管版本支持用户手动更新和卸载。`uvx`、自动更新以及应用内登录流程留待 Windows 验收后排期。保留 Agent 自身的登录方式，握手成功与会话可用分别显示。 [Registry 格式](https://github.com/agentclientprotocol/registry/blob/main/FORMAT.md) · [OpenCode 目录条目](https://github.com/agentclientprotocol/registry/blob/main/opencode/agent.json) · [Codex 目录条目](https://github.com/agentclientprotocol/registry/blob/main/codex-acp/agent.json)

## 代码放置

| 位置 | 职责 |
| --- | --- |
| 新增 `services/acp/registry/` | 读取并缓存官方索引，解析 Agent ID、版本、平台与启动信息。根据条目安装、更新和移除应用管理的副本。安装结果返回已校验的可执行路径、结构化参数和版本。 |
| 新增 `services/acp/registry/local.go` | 为首版支持的 Agent 解析本机候选入口。复用现有 Codex ACP 和 Node 查找逻辑，为 OpenCode 添加平台规则。将找到的普通 CLI 与能握手的 ACP 入口分别返回。 |
| [`services/config/acp.go`](../services/config/acp.go) | 保存 Agent 来源、本地配置 ID、Registry ID、已安装版本、自定义命令及共享默认项。沿用现有配置原子写入，迁移时保留原有 ID。 |
| [`services/chat/agent_settings.go`](../services/chat/agent_settings.go) | 继续作为设置页的 Wails 入口。增加目录列表、安装、取消、手动更新、移除及本机连接操作。安装和下载在聊天主锁之外运行，成功后才发布配置变化。 |
| [`services/chat/acp_runtime.go`](../services/chat/acp_runtime.go) | 加入启动配置解析入口，将目录安装和自定义 Agent 统一解析为现有 `acp.Options`。继续管理活动会话、恢复、取消和授权。PDF 工具通过现有 MCP 桥接。 |
| [`frontend/src/features/SettingsMenu.vue`](../frontend/src/features/SettingsMenu.vue) 与新组件 `frontend/src/features/settings/AgentSettings.vue` | 设置窗口负责导航，由独立组件展示已添加的 Agent、目录和自定义表单，并显示安装进度和分阶段错误。 |
| [`frontend/src/composables/useAppSettings.js`](../frontend/src/composables/useAppSettings.js) 与 [`frontend/src/App.vue`](../frontend/src/App.vue) | 协调设置刷新。安装或移除成功后更新共享 Agent 列表，右侧栏使用现有选择逻辑。 |

安装逻辑属于 `services/acp/registry/`，避免把平台分发细节放进聊天或整应用更新模块。继续用已注册的 `ChatService` 对接 Wails。接口改动后重新生成 `frontend/bindings/`。 [现有服务注册](../main.go) · [绑定与构建](../PROJECT_STRUCTURE.md#回归测试与构建)

## 设置页交互

1. **已添加的 Agent**展示名称、来源、已安装版本和可执行的下一步。默认 Agent 在列表旁选择。已经配置的条目可测试连接或移除，自定义条目可编辑，目录安装的条目可更新。
2. **从目录安装**展示按平台筛选的结果。用户选中 Codex 或 OpenCode 后，可看到官方分发和本机候选。发现可用的 ACP 入口时提供「连接本机安装」。只发现普通 Codex CLI 时，显示「已发现 Codex CLI，需要 ACP 适配器」，并提供目录安装入口。查找失败时显示补救操作，例如选择可执行文件或安装运行时。
3. **添加自定义 Agent**接受名称、可执行文件路径和逐项参数。保存动作和现有「测试连接」入口保留。测试结果明确显示是否通过 ACP 握手。只有 Agent 提供授权状态，或一次会话创建成功后，才显示相应的登录或会话状态。
4. **新建会话**沿用现有右侧栏选择器。未完成的安装不进入选择器。首次发送后维持现有 Agent 固定规则。

## 安装、持久化与迁移

- **官方索引**使用稳定版 JSON。索引读取失败时保留上次有效结果并提示缓存状态，已配置的 Agent 可继续启动。设置文件保存用户的选择，应用数据目录保存可执行安装副本，目录索引单独缓存。
- **二进制分发**按系统与架构选取官方包。在临时目录下载、校验索引提供的 SHA-256 并解包。检查解包路径与最终启动路径均处于安装目录内。完成后按 Agent ID 与版本保存，验证失败或取消时清理临时目录。
- **npm 分发**使用索引指定的包和版本，安装到应用管理的版本目录。Windows 首版使用检测到的 Node/npm，通过可执行文件和参数调用安装工具。运行时识别 npm 包的入口，对 Codex 的 JavaScript 入口使用 Node 直接启动。缺少运行时时给出明确状态。用户自装的可执行文件或 npm 目录仍可通过「连接本机安装」使用。 [Codex 适配器安装方式](https://github.com/agentclientprotocol/codex-acp#installation)
- **更新与会话**先准备新版本，再切换安装记录。当前运行的进程继续使用原版本，新启动的连接使用已激活版本。安装失败时保留已可用的版本。移除目录安装项时仅清理应用管理的文件。移除默认项后，新会话回到内置默认项，已有聊天历史仍可查看。
- **迁移**把当前仅有 `executable`/`args` 的旧条目读为自定义来源，保留 ID、默认项和会话关联。对已经手动配好的 Codex，连接本机入口与改用目录安装都由用户主动选择。

## 实施顺序

1. **目录与数据层。** 为稳定索引、平台筛选和旧配置迁移编写固定样本。接通只读目录与现有设置 API，验证离线和旧数据的读取。
2. **本机发现和安装。** 先接 OpenCode 的 Windows ZIP 路径，再接 Codex 的 npm 路径。现有 `TestACPAgent` 与会话启动共用同一个启动解析逻辑。覆盖失败回滚、取消和重复点击。
3. **重做设置页。** 接上目录入口、安装进度、本机连接和高级表单。更新完毕后验证两个右侧栏的选择器和共享默认项。
4. **Windows 桌面验收。** 重新生成 Wails bindings，运行 `go test ./...` 和前端测试，使用项目任务构建 `bin/hreader.exe`。若补做 macOS 桌面验证，按 `AGENTS.md` 使用隔离的 `HReaderQA.app`，单独报告实测结果。

## 通过条件

| 场景 | 预期结果 |
| --- | --- |
| 电脑只装了普通 Codex CLI | 能看到已发现 CLI、ACP 适配器待安装的状态，完成目录安装后可测试 ACP 握手。 |
| 电脑已安装兼容的 Codex ACP 或 OpenCode | 通过本机入口连接，选择器里看到这项 Agent，无需重复安装。 |
| 官方目录不可达、安装取消或完整性检查失败 | 显示具体失败阶段，已有 Agent 和版本仍可使用，列表中没有半安装条目。 |
| 从目录安装并完成 Agent 授权 | 两处右侧栏均可新建会话，流式回答、停止和恢复通过测试。书籍会话能调用 PDF 搜索、读页并跳转引用。真实 Agent 授权和发问单独验收。 |
| 打开旧配置和旧会话 | 保留显示名称、已选默认项、聊天记录及引用。原地问仍走内置路径。 |
| 更新或移除 | 活跃会话维持原运行进程，后续连接使用新版本。移除目录项仅清理托管文件，移除自定义项仅删除登记。 |

## 实现记录（2026-12-12）

- 新增 `services/acp/registry/`：稳定索引缓存、平台分发选择、SHA-256 校验、ZIP/TAR 原生包解包、npm 包安装与启动入口解析、本机 Codex/OpenCode 和 Node/npm 检测。
- `services/config/acp.go` 升级为来源模型（`custom` / `local` / `registry`），旧配置读取为自定义来源，保留 ID、默认项和会话关联。
- `services/chat` 增加目录列表、安装进度事件、取消、更新、移除、本机连接和已保存 Agent 的连接测试；会话启动与测试连接共用 `resolveACPAgentLaunch`。
- 设置页拆出 `frontend/src/features/settings/AgentSettings.vue`，显示已添加项、平台筛选目录、本机候选、安装进度和自定义表单。
- Windows 已完成 `go test ./...`、前端测试、Wails bindings 生成和 `bin/hreader.exe` 构建。Codex npm 包与 OpenCode Windows 原生包在真实目录上完成安装和 ACP 握手验证。桌面设置、目录安装、本机连接、Agent 选择器和 OpenCode 消息发送已通过 UI 自动化实测；Codex 真实登录发问仍需人工验收。
- OpenCode ACP `2.5.1` 已完成真实发问验收：单轮回答、同会话多轮上下文、H-Reader 重启后 `session/resume`、取消后继续使用均通过。真实书籍会话中 OpenCode 通过现有 MCP 桥调用 `search_pdf`，返回并保存了 `[S1]` 引用。右侧栏 UI 也已实际发送消息并显示流式回答。对应可选 QA 用例为 `TestRealOpenCodePrompt`、`TestRealOpenCodeCancelAndContinue` 和 `TestRealOpenCodePDFTools`。
- 评审修复：缺失 SHA-256 时按 Zed 的方式处理（有校验值强制校验，缺失时尝试 GitHub Release digest，仍无则允许安装并标记未校验）；损坏的托管版本可直接重新安装；目录默认展示全部平台条目；设置页分别显示握手、登录方式、会话状态和未校验状态；本机连接条目编辑后保留来源。
