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

第一次全量运行时，两处批次故障测试前的退出码断言误改已在实现提交内修正。三进程转发另一次在连接刚建立时返回等待响应，安排复跑。专项用例通过。
