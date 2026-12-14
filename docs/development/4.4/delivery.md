# 4.4 开发交付报告

2026-12-14。分支 `codex/sync-4.4`，基线 `eed3610c573140c867d4ef8069215a8fd0ade34c`，最后实现及证据提交 `10b32b301a25419fc8eb6498d0aae2096ef02bcb`。验收方可从同一任务工作树独立复验。开发环境为 macOS 26.7.3 arm64、Go 1.27.4、npm 11.20.0、Wails v3。Windows amd64 通过生产交叉编译，未运行 Windows 构建。

## 实现提交

| 任务 | 提交 | 实现与证据 |
| --- | --- | --- |
| C1 | `4d4dc1b` | 文件导入和网络计划共用写入逻辑。写入能力独立协商，两端各自补齐分页正文。确认引用后端保存的计划，校验设备对、配对代次、范围、记录、引用、原始来源及配置版本。 |
| C2 | `013194e` | 附件按哈希校验、去重、分块及原子发布。预览使用链接内摘要，用户必须逐项选择冲突，确认后只在认证连接上传输必要凭据。 |
| C3 | `1a0758f`、`21aa389` | SQLite V6 升级到 V7。两端暂存经验证的计划与对端准备证明，分别持久化落库与回执。共同基线按原轮上界发布。恢复只继续已有授权批次，未提交侧版本失效时保留另一侧结果并重新比较。同一配置 ID 的明确 Key 选择两端使用同一新操作版本。 |
| C4 | `f5af1b2`、`e3e2b11` | 配对提示与设备列表使用同一个确认入口，显示双方确认、待核实、恢复和双向附件实传。按记录范围刷新。流式会话占用互斥，旧进度和笔记草稿保存使用事务版本保护。 |
| 双进程测量 | `10b32b3` | 测试输出区分比较和提交的双向字节，以及断开前的确认流量和重连后的恢复流量。 |

SQLite 的同步关系、游标和批次不进入备份。网络只交换指定业务记录与必要附件。配置文件与 SQLite 使用同一恢复日志协调，私有暂存和日志使用受限文件权限。撤销配对及完整恢复清除对应同步授权和游标。首次一致、首次有差异均通过实际提交建立共同基线。

## 技术复验记录

| 项目 | 已执行的证据与边界 |
| --- | --- |
| T01 | 备份导出、仅新增、智能合并、完整恢复、事务失败及重开原有测试通过。`TestManualSyncUpgradesAnExistingV6Profile` 验证 V6→V7 保留样本书籍，再次重开可读。`TestSyncRelationshipUpgradeAndRestore` 验证业务、来源位置及备份隔离。 |
| T02 | `TestWritePlanTwoAuthenticatedProcesses` 验证跨端复用本地确认、伪造选择、准备后过期及准备只读。`TestWriteReplayRejectsDifferentManifestAndKeepsVersions` 验证相同批次不同摘要拒绝。原有认证、撤销、V2 兼容及分页大小检查通过。未用 4.3 发布包复跑所有写入拒绝组合。 |
| T03 | `TestFullAndIncrementalProduceEquivalentBusinessPlans` 与 exchange、backup 回归通过，覆盖进度回翻、编辑与删除、聊天分支、原地问、撤回及归属规则。真实落库与重放另见 T08、T10、T11。未对每种冲突分别用网络完整轮和增量轮做落库对照。 |
| T04 | `TestPreviewRetriesIfLocalWriteLandsDuringFinalRemoteCheck` 复现并修复首次、非空增量和空增量的最终复核等待边界。`TestSyncCommitRechecksIndependentConfigInsideTransaction` 验证独立配置变动导致业务事务回滚。`TestWriteCommittedUpperDoesNotAcknowledgeNextWrite` 分别在序号 100 的首端落库后写入独立记录或同一记录 101，原轮只确认到 100，下一有效增量只收一条正文。`TestWritePartialStaleRequiresAnotherConfirmation` 验证未提交侧变化时保留已提交方并重新确认。回执丢失及进程重开另见 T09。未遍历所有发起方向、改删和配置的笛卡尔组合。 |
| T05 | `TestWriteAssetsDeduplicatesAndRepairs` 确认两个会话跨书复用同图实传 0 B，损坏后仅补一份 4 B，再次核对 0 B。原有双向跨书附件索引测试通过。 |
| T06 | `TestWriteAssetFaultsLeaveTheOriginalLinkReusable` 注入截断、坏哈希和取消，数据库及位置维持原值，同一连接用原确认重试成功。`TestWriteAssetDiskFailureDoesNotCommit` 注入目标目录故障并恢复。传输层超限、迟到与重复块由原有网络回归验证。 |
| T07 | `TestWriteCredentialsAreSelectedAfterPreview` 与 `TestWriteCredentialChoicesAndCommonVersionBothDirections` 覆盖无基线、未选拒绝、两种发起方向、单侧修改、并发异改及接口切换后旧选择过期。测试确认响应前预览不含合成凭据。仅使用测试 Key，未发起真实模型请求。 |
| T08 | `TestWriteEstablishesRealBaseline` 在真实配对的两进程上从无基线开始分别提交相同和有差异数据，反向空轮增量为 0 快照、0 正文，单笔记轮只读 1 条正文。包装版取消初次预览后仍显示在线。 |
| T09 | `TestManualSyncRecoversConfigurationAndReceiptAtCrashPoints` 在配置发布前、替换后及数据库回执后真实强退测试进程，重开分别保留应有的准备或已提交状态。`TestWriteResumesAfterLostCommitReceiptAndRestart` 两端重开后继续原批次。`TestWriteResumesAfterResponderDiesDuringCommit` 在首端提交后让首端进程退出，重新连接后完成原批次。 |
| T10 | `TestWriteReplayRejectsDifferentManifestAndKeepsVersions` 连续重发已确认批次，保持原记录、原序号和回执。换摘要拒绝。预约竞争、迟到或取消帧由原有传输测试覆盖。 |
| T11 | `TestWriteThreePairedPeersPreserveOriginalOperation` 在三组隔离进程真实执行 A→B→C，再由 A 与 C 直接确认。原始来源位置与操作 ID 保留，C 的业务版本未重复变化。乱序、缺口、范围及恢复由数据库和增量回归覆盖。 |
| T12 | 慢网竞态套件通过。写入准备取消后同一连接可重试，正式提交后中断只恢复原批次。耗时与字节记录见下表。 |
| T13 | 同一台 Mac 上的两个签名隔离应用实际完成配对、配对后预览取消、设备列表重新预览并确认、两端已确认、反向空增量和读取同步历史。界面未复测断线恢复、关闭处理中窗口与两端并发点击。 |
| T14 | `TestReadingViewsCannotOverwriteNewerProgressOrResurrectDeletedDraftTargets` 和 `TestOnlyAffectedSessionsBlockManualSync` 验证事务版本检查与会话互斥。前端现有草稿、聊天流及阅读交互测试通过。单台 Mac 实测读取了同步后的原地问，尚未执行两窗口同时编辑、远端删除时另存、或慢模型回答中的完整桌面操作。 |

## 构建及回归

- `wails3 generate bindings -clean=true`、`npm --prefix frontend run build`、`go test -count=1 ./...` 通过。
- `node --test $(rg --files frontend/src -g '*.test.js')` 通过，150 项。另一个进程使用 Go 竞态检测复跑手动同步专项。
- `HREADER_SLOW_TEST=1 go test -race -count=1 ./services/backup ./services/network ./services/syncer ./services/database ./services/exchange` 在 C3 技术验收时通过。C4 和末次诊断更改后复跑全量普通 Go 测试、前端生产构建及双进程重点用例。
- macOS arm64 生产 Go 构建、测试包签名与签名核验通过。Windows amd64 生产交叉编译通过，前端资源写入与编译顺序固定后复跑成功。Windows 未执行桌面操作。

重点用例可从任务工作树运行。

```sh
go test -v -count=1 ./services/syncer -run '^TestWrite|TestPreviewRetriesIfLocalWriteLandsDuringFinalRemoteCheck'
go test -v -count=1 ./services/database -run '^TestManualSync|^TestSyncCommitRechecks|^TestReadingViews|^TestOnlyAffectedSessions'
```

## 双进程样本

macOS arm64 本机回环。相同样本包括约 41 本合成书及共享聊天。在有差异样本的一端另写一条笔记。字节只计发起端，依次为发送／接收。首次计时涵盖首次比较、确认及后续反向空预览。字节分别列出比较与确认。

| 场景 | 耗时及收发量 | 快照、正文、附件实传 | 双方回执及游标 |
| --- | --- | --- | --- |
| 首次确认，相同样本 | 268 ms。预览 140／5,207 B，确认 12,788／3,115 B | 预览正文 0，附件 0 B | 双方确认并建立首个共同基线 |
| 首次确认，一条差异 | 311 ms。预览 484／7,008 B，确认 15,438／3,811 B | 发起方预览读取正文 0，反向确认传递发起方新增；附件 0 B | 双方确认，均可读到新增笔记 |
| 反向空轮 | 662／856 B | 0／0 快照，0 正文，0 附件 | 走实际已确认基线；另在强退恢复后复验空轮 |
| 单条笔记 | 245 ms。预览 1,732／3,957 B，确认 5,490／3,450 B | 0／1 快照，1 条正文，双方附件 0 B | 双方确认并各有两条测试笔记 |
| 断开及恢复 | 3.433 s，含终止进程和重连。中断前确认 14,650／2,168 B，恢复 1,200／1,678 B | 恢复未重读业务快照，未重新传递已暂存的数据 | 两端再次确认同一批次。单独重发两次回执未更改业务版本 |

## macOS 桌面样本与剩余验收

按 AGENTS.md 使用同一个临时构建及两个不同 bundle ID、HOME 和测试库。操作 C4 初版的签名测试应用，未使用正式库或真实凭据。确认双方出现同一配对码，点两端的「确认配对」。在发起端点「尝试同步」后取消，设备列表仍显示另一测试应用已连接。再从设备列表点「同步预览」和「确认并同步」，界面显示「两台设备已完成同步」，两列为「已确认」。接收端双击测试 PDF，并点「打开原地问对话」，看到两条合成历史，页码显示 1。接收端反向点「同步预览」并展开诊断，界面显示增量核对、清单 0 页、正文 0 条。用只读 SQLite 核对两端各有一条已确认批次、一个共同关系、一条会话、两条消息和一个锚点。其后的接口标签和双向附件数字已构建并通过自动测试，未用同一桌面流程再点验。

真实双机 U01～U06、Windows 界面、跨平台互连和公网未验收。T13、T14 的剩余桌面场景仍需独立复测。磁盘故障可能留下无引用但已验证的附件对象，备份不会导出这些对象，同步清理保留共享内容。自动同步与默认开关留在 4.5。
