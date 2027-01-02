# H-Reader 项目结构

## Go 代码放置约定

新增 Go 文件时，按职责选择目录，测试文件与被测代码放在同一个包目录下。

- 根目录的 Go 文件只保留 `main.go`，负责嵌入前端资源并调用 `app.Run`。
- `internal/app/` 负责应用启动与退出、窗口管理、Wails 服务注册和跨模块流程协调。
- `services/` 按业务模块组织代码。新增业务逻辑优先放入对应模块，即使该方法会直接暴露给前端。
- `llmkit/` 放置可复用的模型调用、工具执行和上下文管理能力。阅读器特有的对话逻辑放在 `services/chat/`。

例如，导出时由 `internal/app/export.go` 协调保存对话框、进度和取消操作，由 `services/backup/` 负责生成备份归档。

## 目录概览

```text
hreader/
├── main.go                     # 嵌入 frontend/dist 并调用 app.Run
├── internal/app/
│   ├── app.go                  # 注册 Wails 服务与事件，管理应用生命周期
│   ├── window.go               # 创建桌面窗口
│   ├── shutdown.go             # 退出时保存阅读进度并关闭数据库
│   ├── shutdown_test.go        # 退出流程测试
│   ├── network.go              # 设备连接、同步调度和提交事件
│   ├── library.go              # 共享授权、远程目录、PDF 下载与附件补齐
│   ├── migration.go            # 启动时的数据迁移、状态查询和书架入口
│   ├── migration_test.go       # 迁移流程测试
│   ├── export.go               # 导出和备份
│   └── import.go               # 导入和恢复
├── services/
│   ├── book/                   # 书架、阅读进度、大头针、笔记、截图剪贴板
│   ├── chat/                   # 侧栏与页内对话、PDF 工具桥接、上下文统计、会话存储
│   ├── config/                 # 应用设置、API 供应商及模型配置
│   ├── database/               # SQLite 业务数据、附件、变更日志与 V2 升级
│   ├── backup/                 # 备份归档与恢复
│   ├── network/                # 设备发现、配对、加密通道与书库访问权限
│   ├── remotelibrary/          # 远程书库快照、封面和 PDF 分块传输
│   ├── exchange/               # 比较和应用同步记录
│   ├── syncer/                 # 同步预览、提交和自动调度
│   ├── storage/                # 路径、版本、原子写入和旧版 JSON 迁移
│   └── dictionary/             # 内置 ECDICT 词库和离线查询
├── llmkit/                     # 模型请求、工具注册与执行、统一历史、窗口与摘要管理
├── frontend/
│   ├── src/
│   │   ├── main.js             # Vue 应用入口
│   │   ├── App.vue             # 书架、阅读器、聊天侧栏和设置的组装
│   │   ├── features/
│   │   │   ├── Bookshelf/      # 文件夹与 Zotero 书架、网格和列表、首次启动引导
│   │   │   ├── DeviceConnection/ # 配对、共享管理和同步预览
│   │   │   ├── Reader/         # PDF 阅读器、选文菜单和页内交互
│   │   │   ├── ChatPanel/      # 侧栏会话列表、消息展示和输入
│   │   │   └── SettingsMenu.vue # 应用设置及 AI 供应商和模型选择
│   │   ├── components/        # 图片预览和操作确认组件
│   │   └── composables/       # 应用级设置、阅读器控制、截图交付和标注导航
│   ├── bindings/              # Wails 生成的前端绑定
│   ├── public/                # PDF.js Worker、全局样式、字体和第三方许可证
│   └── vite.config.js         # Vite、Vue 和 Wails 插件配置
├── docs/                       # 项目结构与打包指南
├── build/                      # Wails 配置、各平台构建任务和打包资源
├── scripts/package-release.sh  # 从 Git 标签导出源码并构建发布附件
├── Taskfile.yml                 # build、run、dev、package 等任务入口
├── go.mod
└── go.sum
```

构建生成 `frontend/dist/` 和 `bin/`。开发模式读取 `build/config.yml`，桌面应用通过 Vite 加载前端页面。

## 后端模块

| 模块 | 主要入口和职责 |
| --- | --- |
| `services/book/` | `bookservice.go` 管理书籍目录与 PDF 文件访问，`zotero.go` 检测 Zotero 数据目录并只读查询 SQLite，`zotero_local_api.go` 在数据库锁定时通过 Zotero 本地 API 读取文库。`reading_progress.go` 计算书籍哈希，`bookservice.go` 调用数据库保存阅读位置，`annotation_service.go` 保存关联侧栏消息的大头针，`note_service.go` 管理页内笔记。截图相关文件提供 Go 端剪贴板接口。 |
| `services/chat/` | `service.go` 提供 Wails 聊天接口。侧栏会话由 `session_manager.go`、`global_session.go`、`message_handler.go` 和 `store.go` 协作处理。`inline_conversation.go` 管理页内对话。`pdf_tools.go` 定义 PDF 工具并转发前端执行请求，`pdf_context.go` 生成引用和限制返回文本量，`session_context.go` 管理每会话输入上限、草稿估算和缓存用量。`config_manager.go` 负责聊天服务的模型配置。 |
| `services/config/` | `config.go` 负责应用配置的读取与写入，`api_profiles.go` 定义 API 供应商、模型、侧栏与页内模型选择及旧配置迁移。 |
| `services/dictionary/` | `dictionary.go` 读取嵌入的 `ecdict.csv`，为 PDF 选文提供离线英文查词。 |
| `llmkit/` | `client.go` 封装 OpenAI 兼容客户端，`conversation.go` 和 `traced_conversation.go` 管理对话。`context_window.go` 管理最近轮次窗口，`context_budget.go` 管理预算和摘要，`stream_timeout.go` 管理流式超时。工具和历史的具体分工见下文。 |

## 前端入口

| 功能 | 主要文件 |
| --- | --- |
| 外观主题 | [主题设计](themes.md)说明界面、PDF、Mermaid 和原生窗口的关系。[开发指南](development/themes.md)列出组件用色、新增主题和测试步骤。 |
| 书架 | `features/Bookshelf/Bookshelf.vue` 管理目录或集合导航、搜索和视图切换。`useLibrary.js` 扫描目录、检测 Zotero 文库并加载所选模式。`BookGrid.vue` 展示网格或列表，`BookCover.vue` 按需生成 PDF 首页缩略图。 |
| PDF 加载和渲染 | `features/Reader/Reader.vue` 组装阅读器。`usePdfDocument.js` 加载 PDF 并配置 Worker，`usePdfPages.js` 和 `PdfPageShell.vue` 负责页面渲染。 |
| 阅读和选文交互 | 阅读器的 `composables/` 包含缩放、滚动、阅读进度、公式导航及截图逻辑。`SelectionActionMenu.vue` 展示选文操作和查词结果。 |
| 页内标记 | `AnnotationPin.vue` 显示关联侧栏消息的大头针。`NoteMarker.vue` 显示页内笔记和对话标记。`useNotes.js` 管理笔记，`useInlineAsk.js` 与 `InlineAskPopup.vue` 管理页内对话。 |
| 右侧栏对话 | `features/ChatPanel/ChatPanel.vue` 组装会话列表、输入区和消息展示。`useChatStream.js` 处理流式消息和 PDF 工具事件，`useContextPreview.js` 更新草稿的上下文估算，`useStreamStatus.js` 控制读取状态的显示时长。`ChatContextStatus.vue` 提供输入上限选择与缓存统计。 |
| PDF 内容读取 | 阅读器下的 `usePdfEvidence.js` 提取文字、执行搜索和页面读取、生成截图并管理引用跳转。`pdfPageStructure.js` 推断分栏、文字行和搜索范围，`pdfPageReading.js` 按整页或半页组织文字并支持续读。`pdfToolEvents.js` 将执行结果交回 Go 服务。 |
| 截图交付 | 阅读器下的 `useScreenshot.ts` 生成截图，公共 `composables/useScreenshot.js` 负责复制到剪贴板及向已打开的侧栏添加图片附件。 |

前端通过 `frontend/bindings/` 调用 `internal/app/app.go` 中注册的 Wails 服务。应用层服务的绑定位于 `frontend/bindings/hreader/internal/app/`，业务服务的绑定位于 `frontend/bindings/hreader/services/`。绑定由 Wails 生成，修改 Go 服务接口和传输类型后需重新生成。

## AI 请求与 PDF 工具

一次右侧栏提问按以下顺序处理。

1. `ChatPanel.vue` 收集用户文字、图片、选区和当前 PDF 信息，调用聊天服务。
2. `message_handler.go` 加载当前会话。`pdf_tools.go` 设置当前文档的系统说明，准备选区摘录和允许使用的工具。
3. llmkit 组合系统说明、摘要、对话历史和本轮内容，把工具定义放入模型请求的 `tools` 字段。
4. 模型请求查阅 PDF 时，Go 服务通过 Wails 事件交给当前阅读器。`usePdfEvidence.js` 在已打开的 PDF 上执行，`pdfToolEvents.js` 提交文字、来源位置或截图。
5. llmkit 把工具结果加入本轮历史并继续请求模型，直到生成回答。聊天服务保存会话，并返回引用和用量统计。

右侧栏、原地问和书架 AI 共用 `search_pdf`、`read_pdf_pages`、`read_pdf_half` 和按权限启用的 `render_pdf_region`。阅读工具支持整页和左右上下半页，较长页面通过 `nextOffset` 续读。截图工具默认截取整页，也可指定上、下、左、右半页。开启查阅后，右键原地问会提示模型读取点击所在页，允许截图时可按需查看半页或整页。用户手动框选截图仍保留百分比坐标。内部的分栏与文字块用于阅读顺序和搜索定位。

开启 PDF 查阅时，llmkit 还会加入 `recall_tool_history`，用于找回当前会话保存过的摘录和工具结果。两种聊天每轮最多执行 12 次工具调用。次数用完后会要求模型根据已有内容完成回答。右侧栏上下文预估使用同一套模型工具定义，并计入选区和截图坐标。

### llmkit 的职责

| 文件 | 职责 |
| --- | --- |
| `tools.go` | 外部注册工具名称、参数定义和执行函数。按本轮允许列表生成工具定义。 |
| `tool_stream.go` | 执行流式工具循环，处理调用次数、状态回调和最终回答。 |
| `tool_output.go` | 检测输出到正文中的异常工具标记，包括 DSML，配合重试处理。 |
| `conversation.go` | 以完整轮次保存选区摘录、用户消息、工具调用及结果、助手回答，并导入或导出会话。 |
| `tool_history.go` | 将轮次展开为模型消息、估算工具相关 token，并提供历史查询工具。 |
| `traced_conversation.go`、`context_budget.go` | 管理右侧栏的摘要、预算和回溯状态。固定系统说明与会话摘要分别保存。 |
| `context_window.go` | 为原地问选择预算内的最近完整轮次。 |
| `request_usage.go`、`cache_usage.go` | 取得请求用量，将 DeepSeek 缓存字段适配为通用统计字段。 |
| `reasoning.go`、`reasoning_http.go` | 按供应商和模型适配思考强度；没有专用映射时发送通用参数，由接口决定是否接受。DeepSeek 摘要关闭思考模式。 |

### 两种会话的历史管理

| 项目 | 右侧栏 | 原地问 |
| --- | --- | --- |
| 会话类型 | `BudgetConversation` | `WindowConversation` |
| 默认输入范围 | 32K token，可按会话调整 | 总预算 16K，预留 4K 回答空间 |
| 历史进入请求的方式 | 摘要加近期完整轮次 | 最近最多六轮，受 token 预算限制 |
| 超出预算 | 整理较早内容为摘要 | 减少本次携带的较早轮次 |
| 本地保存 | 完整轮次、工具结果、摘要及回溯状态 | 完整轮次和工具结果 |

聊天界面消息与 llmkit 状态在同一事务中分别写入 `chat_messages` 和 `chat_states`。界面消息负责展示和引用，`llm_state_json` 保存模型所需的完整轮次及会话状态。工具调用记录属于各轮历史的一部分。

右侧栏的输入估算包含系统说明、摘要、历史、草稿、图片和工具定义。缓存命中数来自供应商返回的实际用量。多个请求按命中 token 总数与已知输入 token 总数计算比例，部分请求缺少用量时会标注「部分请求」。

## 书架数据流

- **文件夹模式**递归扫描所选目录中的 PDF。前端根据相对路径构建目录树，并按文件名筛选。
- **Zotero 模式**在所选目录含有 `zotero.sqlite` 时自动启用，也可手动切回文件夹模式。Go 服务读取个人文库的集合、父子关系和附件归属，并定位 `storage/` 中已下载的 PDF。数据库锁定时，服务改用 Zotero 的本机 API。API 未启用或无法连接时，书架显示设置引导，并允许重试或切回文件夹模式。
- 两种模式都将本地 PDF 路径交给现有阅读器。网格按需读取 PDF 首页，并在内存中缓存缩略图。

### 自动更新与跨设备进度

- `useShelfUpdates.js` 负责本地书架变更检查，`useLibrary.js` 的 `reconcile()` 比较扫描结果。远程书架可见时，`useRemoteLibraries.js` 每 15 秒检查共享来源，并按目录版本更新当前书库和匹配的 Zotero 文库。
- 同步提交后，`internal/app/network.go` 发出 `sync:committed`。`App.vue` 将 `books` 和 `reading_progress` 记录的书籍哈希经 `Bookshelf.vue`、`BookGrid.vue` 传给 `useShelfProgress.js`。可见行通过 `BookService.ShelfState` 更新页码，屏幕外的行等进入视口再读取。漏收通知时重新核对进度，无需重新加载书库。

### 远程书库与 Zotero 写入

1. `DeviceConnection/DevicePanel.vue` 按设备管理共享。新旧设备默认共享全部现有和新增书库。旧版 `Shared` 字段不再参与授权，`Peer.Excluded` 保存取消共享的书库 ID。服务端通过 `Channel.Shares` 检查当前连接、配对及排除项。
2. `internal/app/library.go` 将书库请求交给 `services/remotelibrary/server.go`。`client.go` 分块下载并校验文件。直接阅读使用缓存，下载副本使用用户选择的目录。`LibrarySources.vue` 提供远程入口，分组标题通过 `--title-font` 跟随当前阅读主题。
3. `services/book/sharing.go` 读取 Zotero 个人账号 ID，生成仅用于当前连接的匹配凭据。`remoteCatalog.js` 按附件键整合匹配文库，优先保留本地 PDF。浏览和阅读不写入 Zotero。
4. 用户确认补齐后，`zotero_restore.go` 核对已有附件记录和文件状态，通过 Zotero 本地 API 写入。`zotero_queue.go` 暂存离线操作。离线读取条目和集合时，`zotero.go` 优先取 `clientVersion` 与本地 API 版本比较，旧表缺少该列时回退到 `version`。真实版本冲突会阻止覆盖。

## 本地数据

所有路径相对于 `os.UserConfigDir()/hreader/`。macOS 为 `~/Library/Application Support/hreader/`，Windows 为 `%AppData%\hreader\`，Linux 默认为 `~/.config/hreader/` 并遵循 `XDG_CONFIG_HOME`。

| 相对位置 | 用途 |
| --- | --- |
| `manifest.json` | 存储版本。版本 2 表示已启用 SQLite。 |
| `config/settings.json` | 设备上的书库路径、来源、上次选择和引导状态。 |
| `config/preferences.json` | WebView 首次初始化时导入旧阅读模式、发送快捷键及提示次数。以后以此文件为准。 |
| `data/providers.json` | 供应商、模型选择及明文 API Key，可随设备同步传输。 |
| `network/identity.json` | 本机身份密钥、配对记录和每台设备的共享排除项。 |
| `cache/remote/` | 远程 PDF 缓存和未完成的分块下载。 |
| `data/zotero-queue/` | 按书库隔离的待提交操作和暂存附件。 |
| `data/hreader.db` | SQLite 业务数据库，启用 WAL，运行时可能有同名的 `-wal` 和 `-shm` 文件。 |
| `data/assets/<前两位>/<SHA-256>` | 聊天消息和模型上下文中可解码的内嵌图片。数据库保存引用，加载时校验并还原。 |
| `backups/legacy/` | 从最早版本升级时保留的旧文件副本，可能含明文 API Key。 |

### 备份导入与恢复

`internal/app/import.go` 管理文件选择、预览和确认。`services/backup/` 校验归档、读写快照及配置，`services/exchange/` 比较两端记录和聊天历史，`services/database/import.go` 管理事务及配置中断恢复。完整恢复前的本机备份位于 `backups/restore/`。界面入口在设置的数据管理页。详见[数据交换规则](data-exchange.md)与[验收路线](data-roadmap.md)。

### 数据库和变更日志

- `books` 按 PDF 内容的 SHA-1 标识书籍。`reading_progress` 保存页码和更新时间。`notes`、`highlights` 和 `annotations` 以书籍哈希和记录 ID 为复合主键，每行保存一条记录的 JSON。
- `chat_sessions` 区分书架、单书和原地问。`chat_messages` 每条消息占一行，按会话内位置排序。`inline_anchors` 保存原地问位置。删除原地问和解除关联笔记链接在同一事务中完成。
- `assets` 和 `session_assets` 记录附件及引用关系。删除会话只清除引用，暂不自动清理无引用的图片。旧的文件路径和远程 URL 保持原样。
- `devices` 保存本机 ID。业务表的触发器在同一事务中写入 `change_log`，记录序号、变更 ID、设备、记录 ID、修订号、操作和时间。删除事件保留，日志不复制消息正文。`origin_seq` 记录来源序号，`record_versions` 包括删除标记。供应商和偏好 JSON 保留原路径，`settings` 仅追踪可交换项的摘要。

### 启动和迁移

`internal/app/migration.go` 负责启动迁移并向前端提供进度和结果。

1. 没有版本文件时，`services/storage/` 先从旧版 `config.json`、`~/.hreader/` 和 `chat_store/scopes/` 生成 V1。Linux 旧配置取自首次升级时的工作目录。升级不要求原 PDF 在线。
2. V1 从 `data/books/` 和 `data/library/` 按文件逐个读入同盘临时数据库，核对记录数、会话索引、外键和 SQLite 完整性。验证成功后通过硬链接发布数据库，最后写入 V2 版本。若中断发生在这两步之间，重启时比对 V1 输入摘要，避免重复导入。迁移冲突时保留文件，按错误路径检查后重试。
3. V2 直接打开已有数据库。旧版文件和 V1 目录作为升级前副本留在原位，不再参与日常读写。旧版后续修改不会自动合并。首次升级应预留足够空间存放新数据与副本。不要删除版本文件来重新导入。

数据库处于 WAL 模式时，不能仅复制运行中的主文件作为完整备份。`internal/app/export.go` 负责原生保存对话框、进度和取消。`services/database/snapshot.go` 通过独立连接读取一致性快照，`services/backup/` 生成带校验清单的 .hreader 文件。完整备份默认包含供应商和明文 Key，可在设置的数据管理页取消。书架的单书及多书导出仅包含对应记录和关联附件。PDF 保留在原位置。Zotero 数据库和附件仍由 Zotero 管理，H-Reader 只读查询 SQLite，编辑和补齐通过授权的本地 API 提交。

## 回归测试与构建

在仓库根目录运行前端回归测试和 Go 测试。

```sh
node --test $(rg --files frontend/src -g '*.test.js')
go test ./...
```

前端测试覆盖共享复选框、进度局部更新、分栏、整页与半页读取、搜索、引用定位、上下文估算和状态显示。Go 测试通过本地模拟接口检查工具循环、历史保存、摘要、调用上限与缓存统计。`services/network/library_test.go` 验证旧配置默认共享、双端授权与取消后的持久化。`services/book/zotero_version_test.go` 验证离线版本比较。

```sh
wails3 generate bindings -clean=true
npm --prefix frontend run build
```

运行 `go test ./services/database -run "^$" -bench=BenchmarkUpgrade -benchtime=1x` 可测量 1,000 本书从 V1 迁入 SQLite 的时间。合成样本有 36,000 个小文件、30,000 个会话和 60,000 条短消息，不包含图片、PDF 和长模型上下文。计时排除样本生成和清理。

需要启动 macOS 应用验证时，按 [AGENTS.md](../AGENTS.md) 使用独立的 `HReaderQA.app` 和测试数据目录。发布打包流程见 [桌面打包指南](packaging.md)。
