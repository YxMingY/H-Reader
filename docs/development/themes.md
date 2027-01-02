# 主题开发指南

[设计目标与改进计划](../themes.md) · [项目架构](../architecture.md) · [测试应用约定](../../AGENTS.md)

以下前端路径以 `frontend/src/` 为起点，命令从仓库根目录执行。

## 新增组件时先选颜色用途

普通组件不需要导入 `readingTheme`。例如，为书架新增一个可以选中的筛选按钮，可直接使用现有变量。

```css
.shelf-filter {
  background: var(--surface);
  border: 1px solid var(--border-color);
  color: var(--text-primary);
}
.shelf-filter svg { stroke: currentColor; }
.shelf-filter:enabled:hover {
  background: var(--reader-tint);
  color: var(--accent-color);
}
.shelf-filter[aria-pressed="true"] {
  background: var(--accent-color);
  color: var(--on-accent);
}
.shelf-filter:focus-visible {
  outline: 2px solid var(--accent-color);
  outline-offset: 2px;
}
.shelf-filter:disabled { color: var(--text-secondary); }
```

按钮用原生 `disabled`，将 `aria-pressed` 与真实选中状态绑定。线框图标继承描边，实心图标用 `fill: currentColor`。保留键盘焦点。

| 场景 | 现有变量 |
| --- | --- |
| 阅读桌面、分组、普通面板、浮层 | `--reader-desk`、`--reader-group`、`--surface`、`--surface-raised` |
| 正文、次要说明、细边框 | `--text-primary`、`--text-secondary`、`--border-color` |
| 强调、强调按钮悬停、按钮前景 | `--accent-color`、`--reader-active`、`--on-accent` |
| 浅选中底色、焦点外晕 | `--reader-tint`、`--focus-halo` |
| 用户气泡、输入框 | `--reader-bubble`、`--reader-field` |
| 成功、警告、错误 | `--success`、`--warning`、`--danger` |
| 已连接、同步动画 | `--device-connected`、`--device-sync` |
| 笔记、图钉、高亮工具图标、PDF 高亮矩形 | `--reader-note`、`--reader-pin`、`--reader-highlight-fill`、`--reader-mark` |

同色不一定同用途。例如果要修改用户气泡，只调整 `--reader-bubble`，不要顺手修改菜单悬停使用的 `--reader-tint`。遇到现有变量无法表达的用途，先判断能否在 [tokens.css](../../frontend/src/styles/tokens.css) 中派生；确实需要各主题独立设计时，再给全部色板加同名变量，并补充前景与背景的对比度测试。

## 新增一套主题

1. 在 [styles/themes](../../frontend/src/styles/themes/) 复制一份接近的色板。文件名和 `data-reading-theme` 选择器使用相同的稳定 ID。设置 `color-scheme`、字体及全部颜色。供 Windows 读取的 `--reader-surface`、`--reader-ink` 使用六位十六进制颜色。
2. 在 [styles/index.css](../../frontend/src/styles/index.css) 静态导入，放在 tokens.css 和 controls.css 之前。在 [useReadingTheme.js](../../frontend/src/composables/useReadingTheme.js) 的 `readingThemes` 中添加条目，例如 `{ id: 'slate', label: '岩灰', paper: 'dark' }`。设置卡片由列表生成，无需手写新卡片。已有主题改显示名时保留 ID。
3. 检查纸张映射。当前 `original` 保留原色，`jade` 正片叠底，`violet` 使用色板纸色和深色滤镜，`dark` 使用公共深色底。仅设置 `--reader-paper` 不会改变固定深色底。新增纸张规则时同时检查加载占位、Canvas、搜索、高亮和链接。
4. 当前仍需核对 [tokens.css](../../frontend/src/styles/tokens.css) 的深色设备状态，以及 [controls.css](../../frontend/src/styles/controls.css) 的搜索色。需要特殊配色时在公共样式处理，避免在多个业务组件里写主题名分支。
5. 更新 [纸张映射测试](../../frontend/src/composables/usePdfAppearance.test.js) 和[色板测试](../../frontend/src/styles/themes.test.js)。核对 [设计说明](../themes.md) 中的配色意图，确保切换后无需重启。

## 排查切换后没有更新的颜色

| 症状 | 检查顺序 |
| --- | --- |
| 只有菜单或设置预览颜色错误 | 检查根元素和最近的局部主题属性。检查别名在哪一层计算，以及 Teleport 后是否仍能继承 |
| 只有齿轮不对 | 检查已连接设备数、SVG 的 currentColor、动画结束时的描边和设备状态变量 |
| 只有 PDF 不对 | 检查实际 `data-pdf-paper`、工具栏临时值、[页面混合模式](../../frontend/src/features/Reader/components/PdfPageShell.vue)和页面隔离。不要直接改写截图用的 Canvas |
| Mermaid 节点正常但箭头不清 | 检查 [mermaidTheme.js](../../frontend/src/features/ChatPanel/diagrams/mermaidTheme.js) 的 lineColor、defaultLinkColor、arrowheadColor 与 signalColor。主题更新后再读取 CSS，保留沙箱、消息端口和 SVG 校验 |
| Windows 标题栏不变 | 检查 [App.vue](../../frontend/src/App.vue) 的平台检测和事件数据，再查 [Windows 处理器](../../internal/app/window_theme_windows.go) 的窗口句柄、高对比度分支和颜色解析 |

## 验证

```sh
node --test frontend/src/styles/themes.test.js frontend/src/composables/useReadingTheme.test.js frontend/src/composables/usePdfAppearance.test.js
node --test $(rg --files frontend/src -g '*.test.js')
npm --prefix frontend run build
```

色板测试检查已注册主题的导入、与雾蓝一致的变量名、Mermaid 映射及指定文字组合至少 4.5:1 的对比度。组件扫描只匹配部分硬编码写法，排除了迁移页、图片预览、PDF 页面和阴影。它无法验证透明叠加、滤镜结果、平台原生控件或全部运行时样式。

手工检查建议使用同一份合成 PDF 和预置的历史问答。

- 切换五套主题，核对设置卡片、书架、弹窗、输入焦点、禁用按钮和键盘导航。
- 用藤灰配原色纸张、暮瓷配深色纸张，再切回跟随主题。拖选高亮、搜索同一个词，临时切回原色，再次点击恢复。重启确认只保存长期选择。
- 在侧栏和原地问检查同一张流程图及带返回虚线的时序图。切换主题后放大、下载 PNG，确认底色、箭头和文字可辨。PDF 截图应保留原始颜色，Mermaid PNG 应保留图表底色。
- 在 Windows 上用相反的系统明暗偏好切换应用主题，并检查高对比度模式。交叉编译只能验证构建。
