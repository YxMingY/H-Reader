# 4.6 开发交付

基线 `3eef6f205bfcd172cc7caf0ae4a1b3e724247190`，分支 `codex/sync-4.6`，最后实现提交 `49b58cdbf9380c7a215f917757385b30fc569a29`。

| 任务 | 实现提交 | 改动 |
| --- | --- | --- |
| E1 | `e177e1015f7d251a88a8041de68794cf526ecb14` | 沿用单窗口的同步通知和刷新队列。窗口重新可见或聚焦时合并核对进程内的显示版本，检测漏收或读取失败后补读本地视图。读取成功后推进版本。阅读器单独刷新标记和进度版本，切书期间旧 PDF 和旧会话响应失效。会话被删时保留实际删除前的草稿，回答期间的会话刷新延后。返回书架等待仍在获取的进度会话，翻页后及时上报可见页。 |
| E2 | `49b58cdbf9380c7a215f917757385b30fc569a29` | 侧栏和原地问共用的原生下拉框增加紧凑边框、单箭头、键盘焦点和禁用样式，截图选项在窄栏自然换行。协议足够且配对缺少 Generation 时提示重新配对，低协议、离线和状态未知分别显示。齿轮和同步预览复核后沿用现有实现。 |

## 自测结果

| 编号 | 实际结果 | 待实机验证 |
| --- | --- | --- |
| T01 | Node 回归模拟通知漏收、首次读取异常、连续恢复事件、已消费通知和切书期间的旧 PDF 与会话响应。空闲恢复的检查只读取本机显示版本。 | 真实双机、应用后台切回和页面稳定性。 |
| T02 | 数据库回归覆盖旧修订号拒绝写入、已删记录防复活。双进程回环复跑独立笔记与回答暂缓、聊天分支收敛、配置冲突和待处理配置。前端回归覆盖生成期间的导航保护和旧书响应丢弃。 | 真实阅读器的页码、缩放、滚动、焦点稳定性和草稿另存交互。 |
| T03 | 前端用例覆盖返回书架等待最终保存及写入失败；数据库用例覆盖快翻上报、原生退出使用最后跟踪页和过期令牌无效；双进程回环用例覆盖同读时进度隔离、后退出的较小页获胜、默认同步与重启后补齐。 | 在同一份多页 PDF 上操作 macOS 正常退出、重新打开并与另一台真机重连。 |
| T04 | Node 验证三档共用状态与持久化。macOS 上以无界面 Edge 渲染真实组件 CSS 和合成控件，常规与窄栏中均显示单箭头、完整文字，截图选项同排对齐或换行。Windows amd64 生产构建交叉编译成功。 | Windows WebView 实机的 100% 和 150% 系统缩放、Tab、方向键、悬停、回答禁用与重启，及 macOS 原生对照。 |
| T05 | Go 验证协议优先级及无 Generation 的旧配对分类。Vue 组件回归验证旧配对、低协议、离线、未知和已开启文案，齿轮的连接计数、完成提示和冲突反馈。合成预览用现有样式在 300 × 245 CSS 像素区域显示三行长标题，滚动后确认与取消按钮均可见，未见横向溢出。 | 原生窄窗口布局、真实连接与成功动画，以及实际旧配对对端的提示。 |

macOS 26.7.3 arm64 上生成并验证了 `HReaderQA.app` 的签名。依据 AGENTS.md 使用独立启动器、bundle ID、临时 HOME、八页合成 PDF 和预置原地问。桌面工具在打开应用时返回 `unknown or expired node_repl continuation`，未获得窗口状态，未点击任何控件。Windows amd64 的结果为交叉编译。U01～U03 与 4.5 单列跟踪的弱网附件、真实三设备验证仍待验收。

## 复现命令

从 4.6 工作树根目录运行。首次生成 bindings 时，`frontend/dist` 需有占位文件供 Go 的 embed 找到路径，随后前端构建会覆盖目录。

```sh
mkdir -p frontend/dist
touch frontend/dist/.binding-bootstrap
wails3 generate bindings -f '-tags production' -clean=true
node --test $(rg --files frontend/src -g '*.test.js')
npm --prefix frontend run build
go test -p 1 -count=1 ./...
git diff 3eef6f2..HEAD --check
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -tags production -o /tmp/hreader-qa46-windows-amd64.exe .
```

Node 26.13.1 共 166 项通过，Go 1.27.4 全量通过。Go 的同步和模拟接口测试在可监听回环端口的测试环境执行。Vite 报告已有的大分块警告，macOS 链接器报告链接目标与部分对象的版本警告。macOS 包按 [AGENTS.md](../../../AGENTS.md) 构建与签名。

可用下列命令单独复跑与阅读退出、回答暂缓和配置冲突直接相关的双进程测试。

```sh
go test -count=1 ./services/database -run 'TestReading(QuitAndStaleView|ViewsCannotOverwriteNewerProgressOrResurrectDeletedDraftTargets)'
go test -count=1 ./services/syncer -run 'Test(SharedReadingDefersOnlyProgress|ScheduledReadingExitCommitsLatestFinalPage|ScheduledAnswerDefersOnlyLinkedRecords|AutomaticSyncDefersOnlyConflictingConfiguration|WriteChatForkConvergence|DefaultSyncConnectionStatus)'
```

## 下拉框组件截图

截图来自 macOS 无界面 Edge。两组使用相同的 556 × 248 CSS 像素视口，列表分别模拟常规与窄栏。倍率为 Chromium 设备缩放模拟。保留在本次测试临时目录。

| 模拟倍率 | 位图尺寸 | 修改前 | 修改后 |
| --- | --- | --- | --- |
| 100% | 556 × 248 | [修改前](/tmp/hreader-qa46-visual/before-1.png) | [修改后](/tmp/hreader-qa46-visual/after-1.png) |
| 150% | 834 × 372 | [修改前](/tmp/hreader-qa46-visual/before-1.5.png) | [修改后](/tmp/hreader-qa46-visual/after-1.5.png) |
