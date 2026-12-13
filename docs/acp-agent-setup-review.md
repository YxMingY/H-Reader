# 外部 Agent 设置问题与托管方式调研

记录日期 2026-12-12。以下两项问题已在同日按 [Agent 目录与安装计划](acp-agent-registry-plan.md) 处理：设置页改为独立的 Agent 组件，提供官方目录、本机连接和自定义表单；Codex ACP、普通 Codex CLI 与 OpenCode 分别检测，并支持 Windows 的 OpenCode 原生包和 Codex npm 包托管安装。

## 待处理问题

### 1. 设置入口难以发现，首次配置需要了解启动细节

目前进入「外部 Agent」后，需要先点「新增 Agent」，再在启动参数下方找到「检测并填入 Windows Codex ACP」。列表会显示可执行文件和参数数量，连接结果只在正在编辑的表单里显示。用户从列表里难以判断某个常用 Agent 能否连接、要安装什么、是否需要登录。用户反馈界面设计存在问题，以上是根据当前实现确认的交互细节。 [设置页](../frontend/src/features/SettingsMenu.vue#L164)

### 2. 当前检测覆盖 Codex ACP 适配器，范围小于本机已有 Agent

我在当前 Windows 终端确认 `codex`、`opencode`、`claude`、`gemini` 和 `node` 都能被找到，`codex-acp` 未出现在 PATH，默认 npm 全局目录也没有该适配器的入口。H-Reader 的检测只查找原生 `codex-acp` 和若干目录中的 npm 适配器入口。仅安装普通 Codex CLI 时，检测会失败。OpenCode、Claude Code、Gemini CLI 当前没有各自的检测入口。在其他位置安装的 Codex 适配器也可能需要手动指定。当前「测试连接」执行 ACP `initialize`，它能验证握手，登录及会话就绪仍需单独判断。 [检测和连接测试](../services/chat/agent_settings.go#L58) · [Codex ACP 适配器](https://github.com/agentclientprotocol/codex-acp#installation)

## 产品对照

| 产品 | 安装与发现 | 托管与登录 |
| --- | --- | --- |
| Zed | 「安装自 ACP Registry」是常用 Agent 的主入口，另有「添加自定义 Agent」填写启动命令、参数与环境变量。安装后出现在新会话列表。 | Zed 托管聊天面板和会话界面，外部 Agent 作为独立进程运行，通常管理自己的登录、模型和配置。普通 CLI 也可在独立的终端会话中运行。 [Zed 外部 Agent](https://zed.dev/docs/ai/external-agents) |
| Obsidian Copilot | 为 OpenCode、Claude Code、Codex 提供专门的配置入口。OpenCode 和 Codex 同时提供 Copilot 托管安装和用户自装两种来源。Claude Code 侧重检测已安装的 CLI，也可填绝对路径。 | 托管安装使用插件验证过的版本。Codex 带适配器与配套运行时，可以在插件里发起登录。Claude 复用 Claude Code 的登录。 [Copilot 设置](https://github.com/logancyang/obsidian-copilot/blob/master/docs/settings.md) · [Copilot 入门](https://github.com/logancyang/obsidian-copilot/blob/master/docs/getting-started.md) |
| JetBrains Air | Air 桌面版随产品提供一批 Agent，也可用 `acp.json` 接入外部 Agent。Air in IDEs 文档另外明确描述了推荐、已安装、可安装三个区域、从目录安装、检测本机 Agent 和自定义条目。 | 桌面版为任务提供各自的工作区。IDE 版可复用 Agent 已有授权，按支持情况也可在会话中发起登录，或使用其他配置的授权来源。目录更新时，活跃会话继续使用已启动的版本。 [Air 桌面版](https://blog.jetbrains.com/air/2026/07/what-s-new-air-gets-more-agents-local-models-and-java-kotlin-code-intelligence/) · [IDE 版 Agent 管理](https://www.jetbrains.com/help/air/air-in-ides-manage-agents.html) · [IDE 版授权](https://www.jetbrains.com/help/air/air-in-ides-authorization.html) |

ACP Registry 的条目描述了按平台启动的方法，可指向预编译二进制、npm 包或 PyPI 包。它可以提供安装和启动所需的信息。本机已有安装的发现仍由客户端按 Agent 和平台实现。例如 Registry 为 Windows 的 OpenCode 指定 `opencode.exe` 和 `acp` 参数，Codex 则可以通过独立适配器启动。 [Registry 格式](https://github.com/agentclientprotocol/registry/blob/main/FORMAT.md) · [OpenCode 条目](https://github.com/agentclientprotocol/registry/blob/main/opencode/agent.json) · [Codex 适配器](https://github.com/agentclientprotocol/codex-acp#installation)

## 可用于下一轮讨论的方向

- 入口先列出常用 Agent 与已配置 Agent。给每项显示下一步，如「连接本机安装」「安装适配器」「登录」或「测试连接」。命令、参数和路径放到自定义或高级设置。
- 为选定的 Agent 定义各自的本机检测与启动规则。分别记录找到 CLI、找到 ACP 入口、握手通过和会话可用。检测不到适配器时，仍可明确显示已经找到的 CLI。
- 先讨论需要托管哪些 Agent。可以从少数经过 Windows 验收的 Agent 开始，再决定是否接入完整 Registry 和更新机制。安装、更新和卸载仅作用于应用托管的副本，用户自装路径保留为独立来源。
