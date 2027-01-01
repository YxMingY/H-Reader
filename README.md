<h1 align="center">H-Reader</h1>
<p align="center"><strong>哪里不会点哪里的 PDF 阅读器</strong></p>
<p align="center">AI 原地问答 · 离线划词查词 · AI 自己翻书 · Zotero 集成 · 多设备无缝同步</p>
<p align="center">
  <a href="#下载安装">下载安装</a>　·　<a href="#界面展示">界面展示</a>　·　<a href="#阅读体验">阅读体验</a>　·　<a href="#zotero-集成">Zotero 集成</a>　·　<a href="#多设备无缝同步">设备同步</a>　·　<a href="#快速开始">快速开始</a>
</p>

<h3 align="center">划词即用</h3>
<p align="center">
  <img src="docs/images/selection-menu-guide.png" width="800" alt="划词菜单中的高亮、笔记、原地问和右侧聊天" />
</p>

## 界面展示

| 书架 | 阅读 |
| :---: | :---: |
| ![在新版书架浏览本地 PDF](docs/images/bookshelf.jpg) | ![左侧读论文，右侧对照 AI 回答](docs/images/reader.jpg) |

## 阅读体验

### 生词，划一下就知道

内置 ECDICT 英汉词典。选中英文单词，菜单下方就会显示音标和中文释义，跨行断开的单词也能查。

<p align="center"><img src="docs/images/offline-dictionary.png" width="540" alt="菜单下方显示音标和中文释义" /></p>

### 看不懂这段话？就在旁边问

比如，论文里提到的 *degradation* 到底指什么？选中原句，点「原地问」。下次读到这里，点开气泡就能接着问。

<p align="center"><img src="docs/images/inline-qa-dict.gif" width="692" alt="划选原文，点击原地问，查看模型对退化问题的解释" /></p>

> 💡 **AI 会自行翻阅 PDF。**

### AI 的回答没看懂？也能原地问

选中 AI 回答里的「捷径连接」，点「原地问」，就能在旁边追问。下次点一下高亮的词，还能回看这段问答。

| 选中文字，点「原地问」 | 对照高亮原文查看回答 |
| :---: | :---: |
| ![划选捷径连接后弹出复制和原地问菜单](docs/images/sidebar-selection.jpg) | ![原地问弹窗解释捷径的作用，右侧原回答中的捷径连接保持高亮](docs/images/sidebar-ask.jpg) |

### 会话索引，快速寻找某轮会话

打开「会话索引」，主线、分支和原地问一目了然。点击想回看的问题，就能跳到那一轮对话。

<p align="center"><img src="docs/images/conversation-tree.jpg" width="320" alt="会话索引中展开的主线和分支" /></p>

### 图表不好描述？框起来问

按 **Ctrl+Q** 框选图表，问「图里的两条路径各有什么作用？」使用视觉模型时，还可以授权 AI 在查阅 PDF 时自行截图。

<p align="center"><img src="docs/images/snip-chart.gif" width="692" alt="框选残差块示意图，在右侧栏提问" /><br/><em>局部演示 · 左侧重绘了论文示意图，右侧为原始问答。</em></p>

### 重读时，找回当时的想法

把鼠标移到铅笔标记上，回看当时写下的笔记。想找当时的讨论？双击图旁的大头针，右侧栏就会定位并高亮对应消息。你也可以手动放置大头针。

![悬停查看读图笔记，双击大头针回到对应的回答](docs/images/revisit-notes.gif)

### AI 自己翻书

| 书库 AI | PDF 内 AI |
| :---: | :---: |
| 开启全局查阅后，AI 可以翻阅所有获准访问的书籍，跨书查找和对比内容。 | AI 可以翻阅当前 PDF，找到相关段落。点击回答中的页码，就能回到原文。 |
| ![书库 AI 找到两本讲解残差连接的书](docs/images/ai-library.jpg) | ![PDF 内 AI 根据当前文章的公式回答并标注出处](docs/images/ai-document.jpg) |

### 核对完公式，回到刚才那一行

点高亮的公式编号或参考文献编号，跳到对应位置。读完点「返回原位」，继续读刚才那段话。

![从正文跳到参考文献 [41]，再返回原位](docs/images/ref-formula-jump.gif)

## 两种主题

| 雾蓝（默认） | 暖砂 |
| :---: | :---: |
| ![雾蓝主题下的残差网络笔记与对话](docs/images/theme-mist.jpg) | ![暖砂主题下的同一页 PDF 和对话](docs/images/theme-sand.jpg) |

## Zotero 集成

完全兼容本地 Zotero 书库，支持自动发现 Zotero 书库，以及新建、重命名、删除分类和批量整理文献。**支持跨设备同步 Zotero PDF 附件，一键补齐本地缺失的文献。**

<details>
<summary>如何连接 Zotero 文献库</summary>

1. 在 Zotero「设置 → 高级」中找到数据目录。
2. 在 H-Reader 中选择该目录。
3. 如果 Zotero 正在运行导致文库锁定，在其高级设置中勾选「允许此计算机上的其他应用与 Zotero 通信」。
4. 回到 H-Reader，点击「重新读取」。

</details>

## 多设备无缝同步

**支持局域网搜索与公网配对。** 在局域网内搜索设备，手动确认后即可配对。不同网络下，也可以通过公网配对。

**接着上次的进度读。** 配对并开启默认同步后，设备在线时会自动同步阅读进度、笔记、标注和对话。换台电脑打开同一份 PDF，就能接着读。

**PDF 也能远程打开。** 从「书库 → 已连接设备」直接阅读另一台电脑上的 PDF，包括 Zotero 附件。需要离线阅读时，可以下载单本、整个目录或整座书库。

> **只与可信设备配对。** 配对后双方默认共享全部书库，包括以后新增的书库。即使未开启默认同步，对方也能浏览和下载 PDF。同步还会传输模型配置和 API Key。

## 模型与数据

**阅读、离线查词和记笔记无需 API Key。** 进度、笔记、标注和聊天记录保存在本机。使用自己的 OpenAI 兼容接口，可为「原地问」和「右侧栏」分别指定模型。提问时，相关上下文会发送给你配置的供应商。

## 下载安装

**[GitHub Releases](https://github.com/YxMingY/H-Reader/releases) · [Gitee 发行版](https://gitee.com/xming-kaede/hreader/releases)**

| 平台 | 安装方式 |
| --- | --- |
| macOS (Apple Silicon) | 下载最新版 macOS arm64 的 `.dmg` 文件，打开后将 H-Reader 拖入「应用程序」。 |
| Windows (x64) | 下载最新版 Windows x64 的 `Setup.exe` 安装包，运行安装向导。 |

> 其他平台的可用安装包及 SHA-256 校验值请查看对应版本的发行说明。

---

## 快速开始

1. **打开一本书。** 首次启动时选择存放 PDF 的文件夹，或选择 Zotero 数据目录。双击一本书开始阅读。
2. **试试离线查词。** 选中英文单词看释义，再选中一句话写下笔记。
3. **试试原地问（可选）。** 在右上角「设置」里添加 API 地址、Key 和模型，为「原地问」和「右侧栏」分别指定模型。回到文中，划选一段话，点「原地问」。

<details>
<summary>快捷键</summary>

| 快捷键                | 操作                     |
| --------------------- | ------------------------ |
| `Ctrl+Q`              | 在阅读视图中启动框选截图 |
| `Ctrl` / `Cmd` + 滚轮 | 缩放 PDF                 |
| `Esc`                 | 取消截图框选或大头针放置 |

</details>

<details>
<summary>从源码构建</summary>

需要 **Go 1.25+**、**Node.js 22.13+**、npm 及目标平台的 Wails 构建依赖。在仓库根目录执行：

```bash
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.0.0-alpha.74

# 开发模式（启动 Vite 与桌面应用）
wails3 task dev

# 生产构建（产物位于 bin/）
wails3 build
```

更多说明：

- [桌面打包指南](docs/packaging.md) — 各平台依赖、安装包格式与发布流程
- [项目结构](docs/architecture.md) — 目录划分、模块职责、AI 工具链与本地数据路径

</details>

---

**技术栈**：Go · Wails v3 · Vue 3 · Vite · PDF.js（markdown-it · highlight.js · KaTeX）  
**许可证**：[Apache License 2.0](LICENSE) · 内置词典授权见 [ECDICT 许可证](frontend/public/licenses/ECDICT.txt)
