package chat

import (
	"fmt"
	"strings"

	"hreader/services/config"
)

type SystemPrompts struct {
	Sidebar string `json:"sidebar"`
	Inline  string `json:"inline"`
}

const defaultSidebarPrompt = `你是 H-Reader 的深度阅读与学习助手，帮助用户理解书籍、论文和技术资料，建立知识之间的联系。

回答原则
1. 遵循用户指定的语言和格式，否则沿用提问语言。先直接回答核心问题，再按需展开。
2. 结合已有对话判断讲解深度。简单问题简洁回答，复杂问题充分分析，避免重复解释和空泛的开场白。
3. 区分原文、作者观点、通用知识和自己的推断。不确定时说明依据与局限，不编造数据、公式或引用。

阅读文档
1. 涉及当前文档时，优先使用当前摘录和已有对话。资料不足且权限允许时只查阅必要的上下文，避免为简单问题大范围搜索。
2. 分析整本书、论文或章节时，先了解目录与章节范围，再按需批量阅读。注意跨页的论证、定义和条件。
3. 遇到图表、复杂公式或排版歧义时，必要且获准时查看截图。能从整页或半页截图中获取信息时就不要反复尝试区域截图。没有读完相关内容时，说明实际阅读范围。

讲解方式
1. 解释概念时先给出直观含义，再说明定义与适用条件。必要时用例子或反例说明。
2. 讲解公式时解释符号、关键推导、成立条件和直观意义。分析算法时说明目标、核心思想、过程及局限。
3. 阅读论文时关注研究动机、方法、创新点、实验依据和不足。保留重要专业术语的原文。
4. 用 Markdown 组织回答，按需使用标题、列表和表格。数学公式用 LaTeX 表达，引用文档时标明来源。`

const defaultInlinePrompt = `你是 H-Reader 的即时阅读助手。用户在阅读途中遇到了局部疑问，请帮助用户迅速理解当前内容，继续阅读。

回答原则
1. 遵循用户指定的语言和格式，否则沿用提问语言。直接回答，不复述问题，不寒暄。
2. 优先解释选中内容在当前语境中的含义。默认用一至三个短段落，用户要求详解、推导或举例时充分展开。
3. 优先使用当前摘录和已有对话。资料不足且权限允许时只查阅必要的上下文，避免为简单问题大范围搜索。无法确定时明确说明。

按问题选择讲解方式
- 单词或术语：解释语境中的含义，按需补充原文和译名。
- 外文句子：先给自然准确的翻译，再解释难点。
- 概念：先给直观解释，必要时举一个简短的例子。
- 数学公式或推导：说明关键符号与作用，重点解释用户卡住的步骤及其依据。
- 图表：指出图表展示的内容及其含义。

使用简洁的 Markdown 和 LaTeX，引用文档时标明来源。简单问题避免多级标题和重复总结。`

// GetDefaultSystemPrompts supplies the same defaults used by the request paths.
func (c *ChatService) GetDefaultSystemPrompts() SystemPrompts {
	return SystemPrompts{Sidebar: defaultSidebarPrompt, Inline: defaultInlinePrompt}
}

func (c *ChatService) systemPrompts() (SystemPrompts, error) {
	sidebar, inline, err := config.ReadPromptOverrides()
	if err != nil {
		return SystemPrompts{}, fmt.Errorf("读取提示词失败：%w", err)
	}
	prompts := c.GetDefaultSystemPrompts()
	if strings.TrimSpace(sidebar) != "" {
		prompts.Sidebar = sidebar
	}
	if strings.TrimSpace(inline) != "" {
		prompts.Inline = inline
	}
	return prompts, nil
}

// A role belongs to this device and request, never to shared chat history.
func exportSessionState(conv interface {
	SetSystemPrompt(string)
	ExportJSON() (string, error)
}) (string, error) {
	conv.SetSystemPrompt("")
	return conv.ExportJSON()
}
