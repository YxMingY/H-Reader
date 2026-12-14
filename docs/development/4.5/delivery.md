# 4.5 开发交付

## D1 · 设备对设置

任务分支 `codex/sync-4.5`，基线 `62403df`，实现及测试 `5c28f61`。macOS arm64，同机隔离进程，合成业务数据。

- T01。已有 V7 关系升级后保持同一基线和游标，默认设置初始关闭。通过真实 TLS 配对验证取消、过期令牌和有效确认。A/B 双向开启，A/C 关闭。重启及普通手动确认后 A/B 仍开启。
- T02。对端处理 `write.confirm` 后丢弃其回执。两端各观察到关闭或待核对，调度许可未生效。重启恢复后两端开启。关闭一端的进程后在另一端关闭设置，重连时协调关闭版本。重放旧开启状态后仍关闭，显式重新确认取得新许可。
- T03。旧许可无法执行调度替身，新许可可执行一次。撤销后无法交换设置，重新配对默认关闭。验证写协议 0、1、2 的协商。真实队列及已提交自动批次将与 D2、D3 一起复验。本批的单端已提交和回执恢复使用手动确认路径。
- 生产前端构建通过，已重新生成 Wails 绑定。桌面点击、Windows 构建及真实双机留待后续验收。生产界面只展示设置状态。

```sh
go test -count=1 -v ./services/syncer ./services/database ./services/network -run 'TestDefaultSync|TestSyncRelationshipUpgradeAndRestore'
wails3 generate bindings -clean=true
npm --prefix frontend run build
git diff --check
```

第一次全量运行时，批次故障测试的退出码断言误改，在实现提交内修正。三进程转发曾在连接刚建立时返回等待响应。修正后全量 Go 回归和专项用例均通过。

## D2 · 未决凭据冲突

实现及测试 `8b1cd93`，沿用 D1 的任务分支、基线和本机平台。两端经真实 TLS 配对，模型请求只发到合成环回服务。SQLite V9 新增设备对未决索引，保留受影响配置原有的本机共同版本指纹。索引记录双方操作版本与依赖 ID。

| 用例 | 实际结果 |
| --- | --- |
| T03 补充 | 对端在 `write.ready` 后关闭，准备批次未落库。对端落库后关闭并丢弃 `write.commit` 回执，同一批次重启后核实。两端笔记数分别为 2 和 3。关闭后新增的第 3 条留在写入端。 |
| T04 | 双方已确认到来源序号 100。101 的 Key 和 103 的模型选择分别保存为 `configuration` 缺口，102 与 104～105 保存为 `observed`。两条笔记与独立配置生效，依赖选择维持旧值。重启并反向检查保留一个待办。新批次写入序号 106 的笔记，同时保留缺口。确认选择后，101～103 包含在连续确认范围内。通过日志查询确认 100、102 各只写入一次。 |
| T05 | 两种选择分别确认正确的合成 Key。确认前修改接口，旧选择被拒绝。对端处理 `write.confirm` 后丢失最终回执，发起端保留待处理项。重启后核实同一批次，双方清除待办。另由对端反向发起，已运行的聊天服务向环回模拟接口发起下一次请求，接口、模型和授权头与选择一致。未决索引的测试检查未发现合成 Key 明文。 |
| T06 | 待办是唯一剩余项时，重启和反向检查返回一个待办及空批次 ID。手动预览仍要求选择，选项提交前的配置修改会使旧预览失效。重算确认后回到无待办、无新批次的增量检查。 |

```sh
go test -count=2 ./services/syncer -run '^(TestAutomatic|TestDefaultSync)'
go test -count=1 ./...
HREADER_SLOW_TEST=1 go test -race -count=1 ./services/backup ./services/network ./services/syncer ./services/database ./services/exchange ./services/chat ./services/config
node --test $(rg --files frontend/src -g '*.test.js')
wails3 generate bindings -clean=true
npm --prefix frontend run build
git diff --check
```

同机专项连续两轮通过。前端 153 项通过，生产前端构建通过。构建仍报告已有大分块提示，Go 链接器仍报告 macOS 部署版本警告。限定权限的首次回归无法绑定环回端口和写 Go 缓存，已在允许测试端口的环境复跑。一次全量回归的既有传输字节计数用例出现瞬态差异，随后单独连续十次通过。另一次与慢网竞态并跑时，既有同读测试的双进程重连超时。慢网竞态七包全部通过，结束后单独复跑全量 Go 测试通过。

D2 自动轮次由 Go 夹具直接进入，设备面板提供脱敏选择入口。真实业务事件、调度计时器、自动结果通知及活动准备的取消接入留给 D3。本轮未操作桌面、未构建或运行 Windows、未测真实双机。等待 D1、D2 独立验收。
