/**
 * useTools - 工具函数 Composable
 * 
 * 提供聊天面板所需的工具函数：
 * - Markdown 渲染（支持代码高亮、链接识别、自动换行）
 * - LaTeX 数学公式渲染（支持 $...$、$$...$$、\(...\)、\[...\] 等多种语法，使用 KaTeX）
 * - 集成 highlight.js 实现语法高亮
 * 
 * @returns {Object} 工具函数集合
 */

import { diagramFence, registerSvgBlocks } from '../diagrams/renderers.js';
import MarkdownIt from 'markdown-it';
import texmath from 'markdown-it-texmath';
import katex from 'katex';
import hljs from 'highlight.js';

import 'katex/dist/katex.min.css';

// CommonMark treats the ** in “**工作原理：**先读取” as an opener.
// Allow it to close bold text before a Han character, keeping markdown-it's pairing rules.
function allowBoldBeforeChinese({ tokens, delimiters, tokens_meta }) {
  function adjust(markers) {
    for (let i = 0; i < markers.length; i++) {
      const first = markers[i];
      if (first.marker !== 0x2a || first.length !== 2 || first.close) continue;
      // markdown-it stores one delimiter per star.
      const second = markers[i + 1];
      i++;
      const before = tokens[first.token - 1];
      const after = tokens[second.token + 1];
      if (before?.type === 'text' && /\p{P}$/u.test(before.content) &&
          after?.type === 'text' && /^\p{Script=Han}/u.test(after.content)) {
        first.close = second.close = true;
      }
    }
  }

  adjust(delimiters);
  for (const meta of tokens_meta) {
    if (meta?.delimiters) adjust(meta.delimiters);
  }
}

export function useTools() {
  // ========================================
  // Markdown 渲染器配置
  // ========================================

  /**
   * Markdown 渲染器实例
   * 
   * 配置说明：
   * - breaks: true - 将换行符转换为 <br> 标签，实现自动换行
   * - linkify: true - 自动识别并转换 URL 为可点击链接
   * - typographer: true - 启用排版优化（如引号转换）
   * - highlight - 自定义代码高亮函数
   * 
   * 插件：
   * - markdown-it-texmath - 支持 LaTeX 数学公式渲染（基于 KaTeX）
   *   - 行内公式：$...$ 或 \(...\)
   *   - 块级公式：$$...$$ 或 \[...\]
   * 
   * 高亮策略：
   * 1. 优先使用指定的语言进行高亮
   * 2. 如果指定语言失败，回退到自动检测
   * 3. 如果都失败，返回空字符串（不影响消息渲染）
   */
  const markdownRenderer = new MarkdownIt({
    breaks: true,
    linkify: true,
    typographer: true,
    highlight(code, language) {
      // 尝试使用指定语言高亮
      if (language && hljs.getLanguage(language)) {
        try {
          const highlighted = hljs.highlight(code, { language, ignoreIllegals: true }).value;
          return `<pre class="hljs"><code class="language-${language}">${highlighted}</code></pre>`;
        } catch (err) {
          // 回退到纯文本输出，避免高亮失败影响消息渲染
        }
      }

      // 回退到自动检测语言
      try {
        const highlighted = hljs.highlightAuto(code).value;
        return `<pre class="hljs"><code>${highlighted}</code></pre>`;
      } catch (err) {
        return '';
      }
    },
  });

  registerSvgBlocks(markdownRenderer);
  markdownRenderer.inline.ruler2.before('balance_pairs', 'bold_before_chinese', allowBoldBeforeChinese);

  // Only answer views opt into scrollable tables. Keep native table semantics.
  markdownRenderer.renderer.rules.table_open = (tokens, index, options, env, renderer) => {
    const table = renderer.renderToken(tokens, index, options);
    return env.scrollTables
      ? '<div class="answer-table" role="region" aria-label="表格" tabindex="0">' + table
      : table;
  };
  markdownRenderer.renderer.rules.table_close = (tokens, index, options, env, renderer) => {
    const end = renderer.renderToken(tokens, index, options);
    return env.scrollTables ? end + '</div>\n' : end;
  };

  // 启用 texmath 插件以支持 LaTeX 数学公式
  // 配置说明：
  // - engine: katex - 使用 KaTeX 作为渲染引擎
  // - delimiters: 支持的分隔符类型
  //   - 'dollars': $...$ (行内) 和 $$...$$ (块级)
  //   - 'brackets': \(...\) (行内) 和 \[...\] (块级)
  //   - 'doxygen': \f$...\f$ (行内), \f(...\f) (行内), \f[...\f] (块级)
  //   - 可以使用数组组合多种类型，如 ['dollars', 'brackets']
  //   - 也可以自定义分隔符规则（见下方配置）
  // - throwOnError: false - 渲染错误时不抛出异常，而是显示原始文本（适合流式输出）
  // - errorColor: '#cc0000' - 错误文本的颜色
  // - katexOptions: KaTeX 渲染选项
  //   - macros: {} - 自定义宏定义
  //   - strict: false - 允许非标准语法
  // 
  // 流式输出适配：
  // - throwOnError: false 确保不完整的公式不会导致渲染失败
  // - 未闭合的公式符号会被当作普通文本处理，等后续内容到达后重新渲染
  markdownRenderer.use(texmath, {
    engine: katex,
    delimiters: ['dollars', 'brackets'], // 同时支持 $...$ 和 \(...\) 两种语法
    throwOnError: false,
    errorColor: '#cc0000',
    katexOptions: {
      macros: {},
      strict: false, // 允许更宽松的语法解析
    },
  });

  for (const rule of ['fence', 'code_block']) {
    const renderCode = markdownRenderer.renderer.rules[rule];
    markdownRenderer.renderer.rules[rule] = (tokens, index, options, env, renderer) => {
      if (rule === 'fence' && env.diagrams) {
        const placeholder = diagramFence(tokens[index], env);
        if (placeholder) return placeholder;
      }
      const codeHtml = renderCode(tokens, index, options, env, renderer);
      if (!env.copyCode) return codeHtml;

      return `<div class="copyable-code-block"><button type="button" class="code-copy-btn"
        title="复制代码" aria-label="复制代码"><svg viewBox="0 0 24 24" aria-hidden="true">
        <rect x="8" y="8" width="13" height="13" rx="2" />
        <path d="M5 16c-1.1 0-2-.9-2-2V5c0-1.1.9-2 2-2h9c1.1 0 2 .9 2 2" />
        </svg></button>${codeHtml}</div>\n`;
    };
  }

  function normalizeMath(text, streaming) {
    const inlineCodes = [];
    const protectedText = text.replace(/`[^`]+`/g, (code) => {
      const marker = `__INLINE_CODE_${inlineCodes.length}__`;
      inlineCodes.push(code);
      return marker;
    });

    const bareBlockMath = streaming
      ? /(?:^|\n)\[([^\]]+)\](?=\r?\n)/g
      : /(?:^|\n)\[([^\]]+)\](?=$|\n)/gm;

    return protectedText
      .replace(bareBlockMath, (_, formula) => `\n$$${formula.trim()}$$\n`)
      .replace(/\\\[([^\]]+?)\\\]/g, (_, formula) => `$$${formula}$$`)
      .replace(/\$\x20*([^\n$]+?)\x20*\$/g, (_, formula) => `$${formula.trim()}$`)
      .replace(/__INLINE_CODE_(\d+)__/g, (marker, index) => inlineCodes[index] ?? marker);
  }

  function renderMarkdown(content, streaming = false, { copyCode = false, diagrams, scrollTables = false } = {}) {
    const text = String(content || '').replace(/\r\n?/g, '\n');
    const lines = text.split('\n');
    const tokens = [];
    markdownRenderer.block.parse(text, markdownRenderer, { diagrams }, tokens);

    // 公式预处理只作用于代码块以外的文本，保留代码中的空白和公式符号。
    const parts = [];
    let nextLine = 0;
    for (const { type, map } of tokens) {
      if (type !== 'fence' && type !== 'code_block' && type !== 'svg_block') continue;
      const [start, end] = map;
      if (nextLine < start) {
        parts.push(normalizeMath(lines.slice(nextLine, start).join('\n'), false));
      }
      parts.push(lines.slice(start, end).join('\n'));
      nextLine = end;
    }
    if (nextLine < lines.length) {
      parts.push(normalizeMath(lines.slice(nextLine).join('\n'), streaming));
    }

    const normalized = parts.join('\n');
    return markdownRenderer.render(normalized, {
      copyCode, diagrams, scrollTables, streaming, lineCount: normalized.split('\n').length - Number(normalized.endsWith('\n')),
    });
  }

  return {
    renderMarkdown,
  };
}
