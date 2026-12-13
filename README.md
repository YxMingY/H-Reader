# H-Reader

**哪里不会点哪里的桌面 PDF 阅读器。**

专为论文、教材与技术文档打造——不用在浏览器、翻译软件和笔记工具之间来回切换，直接在页面上完成查词、批注、提问与原文核对。

[下载安装](#下载安装) · [核心功能](#核心功能) · [快速开始](#快速开始) · [快捷键](#快捷键) · [从源码构建](#从源码构建)

<p align="center">
  <img src="docs/images/hero-overview.png" alt="H-Reader 主界面预览" width="572" />
</p>

---

## 核心功能

### 1. 划词即用，一栏完成高频操作

在 PDF 中选中文字即可唤起浮动菜单，不仅划词还能划句。

<p align="center">
  <img src="docs/images/selection-menu-guide.png" alt="划词菜单操作一览" width="600" />
</p>

选中英文单词时，菜单下方还会直接显示内置 ECDICT 词典的音标与中文释义（支持跨行断词）：

<p align="center">
  <img src="docs/images/offline-dictionary.png" alt="离线英汉查词实拍" width="460" />
</p>

### 2. 引用与公式点哪跳哪，看完一键返回

自动高亮论文中的参考文献编号与公式编号，点击即可直达对应参考文献或公式位置，核对完点「返回原位」无缝回到刚才读的那一行，不用手动翻页来回找。

<p align="center">
  <img src="docs/images/ref-formula-jump.gif" alt="引用编号跳转与返回原位演示" width="572" />
</p>

### 3. 两种 AI 伴读方式，不打断阅读节奏

不必把整篇 PDF 拖进聊天框，按阅读场景选择更顺手的方式：

| 方式           | 适合场景                                 | 特点                                                            |
| -------------- | ---------------------------------------- | --------------------------------------------------------------- |
| **原地问**     | 遇到难懂的段落或公式，就地快速搞懂       | 选中文字直接弹出气泡提问，问答留在当前页面位置，随时点开追问    |
| **右侧栏对话** | 跨段落对比、全文梳理、图表分析与持续深聊 | 支持同时引用多段选文、框选/粘贴截图，按会话预算管理长对话上下文 |

<p align="center">
  <img src="docs/images/inline-qa-dict.gif" alt="划词查词与原地问演示" width="580" />
</p>

### 4. AI 自己「翻书」，每条回答都有出处

- **按需精读**：开启「允许 AI 查阅 PDF」后，AI 会**自主搜索**全文，按需读取整页。
- **看懂图表与公式**：支持**整页截图**、**框选截图**或直接**粘贴图片**；开启截图权限后，AI 也能按需**自主截图**（需支持视觉输入的模型）。

<p align="center">
  <img src="docs/images/snip-chart.gif" alt="框选截图解析图表" width="572" />
</p>

### 5. 把思考和笔记钉在论文原处

- **页内笔记 & 原地问答**：划词或右键即可**记录笔记**或发起原地提问，批注直接锚定在段落旁。
- **📌 大头针关联**：右侧栏消息自动在PDF页面上与大头针关联，双击即可跳转至该消息。（也可手动放置大头针）

<p align="center">
  <img src="docs/images/pin-and-notes.png" alt="页内笔记与大头针关联" width="558" />
</p>

### 6. 文件夹 & Zotero 双模式书架

支持本地文件夹（缩略图/列表视图、自动保存阅读进度）或者 Zotero 数据目录直连，按集合树浏览并检索本地 PDF。

<p align="center">
  <img src="docs/images/library-zotero.png" alt="Zotero 与文件夹双模式书架" width="572" />
</p>

### 7. 上下文可控，数据留在本地

- **自定义模型（BYOK）**：支持 OpenAI 兼容接口，可为「原地问」和「右侧栏」分别配置供应商与模型。
- **透明的上下文与缓存**：右侧栏实时估算当前 Token 用量与缓存命中率，支持按会话自由调节上下文上限。
- **本地优先**：阅读进度、笔记、标注与聊天记录全部保存在本地（仅在你主动向 AI 提问时，将选文及授权读取的片段发送至你配置的 API）。

---

## 下载安装

**[GitHub Releases](https://github.com/YxMingY/H-Reader/releases) · [Gitee 发行版](https://gitee.com/xming-kaede/hreader/releases)**

| 平台                  | 安装方式                                   |
| --------------------- | ------------------------------------------ |
| macOS (Apple Silicon) | 下载 `macOS-arm64.dmg`，拖入「应用程序」   |
| Windows (x64)         | 下载 `Windows-x64-Setup.exe`，运行安装向导 |

> 其他平台版本（macOS Intel/通用版、Linux DEB/AppImage 等）及 `SHA256SUMS.txt` 校验值请见对应版本的发行页附件。

H-Reader 每次启动时检查 GitHub 和 Gitee 的 Release，也可在「设置 → 通用 → 软件更新」手动检查。发现新版后，可选择「暂不更新」或「更新」。选择更新后，应用会下载并校验安装包、安装新版并重启。两站提供同一新版的安装包时，优先从 GitHub 下载，失败后尝试 Gitee。系统可能要求安装授权。发行页提供当前安装方式对应的附件和校验值时，应用内可直接更新。从没有更新功能的旧版本升级时，需要先手动安装一次。

---

## 快速开始

1. **选择书库**：首次启动选择存放 PDF 的文件夹进入书架（阅读、离线查词和笔记无需配置 AI 即可使用）。
2. **接入 Zotero（可选）**：在 Zotero「设置 → 高级」找到数据目录并在 H-Reader 中选择，程序会自动切换为 Zotero 模式；若 Zotero 正在运行导致库锁定，在 Zotero 高级设置中开启「允许此计算机上的其他应用与 Zotero 通信」后点击「重新读取」即可。
3. **配置 AI**：点击右上角「设置」，添加 OpenAI 兼容接口的 API 地址、Key 与模型，并分别为「原地问」和「右侧栏」指定模型。
4. **开始阅读**：划词查词、记笔记或「原地问」，或打开右侧栏展开深度讨论。

---

## 快捷键

| 快捷键                | 操作                     |
| --------------------- | ------------------------ |
| `Ctrl+Q` / `Cmd+Q`    | 在阅读视图中启动框选截图 |
| `Ctrl` / `Cmd` + 滚轮 | 缩放 PDF                 |
| `Esc`                 | 取消截图框选或大头针放置 |

---

## 从源码构建

需要 **Go 1.25+**、**Node.js 22.13+**、npm 及目标平台的 Wails 构建依赖。在仓库根目录执行：

```bash
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.0.0-alpha.74

# 开发模式（启动 Vite 与桌面应用）
wails3 task dev

# 生产构建（产物位于 bin/）
wails3 build
```

更多说明：

- [桌面打包指南](PACKAGING.md) — 各平台依赖、安装包格式与发布流程
- [项目结构](PROJECT_STRUCTURE.md) — 目录划分、模块职责、AI 工具链与本地数据路径

---

**技术栈**：Go · Wails v3 · Vue 3 · Vite · PDF.js（markdown-it · highlight.js · KaTeX）  
**许可证**：[Apache License 2.0](LICENSE) · 内置词典授权见 [ECDICT 许可证](frontend/public/licenses/ECDICT.txt)
