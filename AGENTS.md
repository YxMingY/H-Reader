# H-Reader 开发约定

新增或移动 Go 文件时，遵循[项目架构中的 Go 代码放置约定](docs/architecture.md#go-代码放置约定)。根目录的 Go 文件只保留 `main.go`，应用协调逻辑放在 `internal/app/`，业务逻辑放在 `services/`，通用模型能力放在 `llmkit/`。

# H-Reader 的 macOS 打包版测试

需要验证 macOS 双击启动、PDF 交互、系统剪贴板或重启恢复时，使用独立的测试应用。H-Reader 启动后正常运行自己的 Wails 桌面进程。agent 通过桌面操作工具点击这个进程的窗口，在终端核对测试目录里的文件。

## 隔离方式

- 每次创建一个临时目录，里面放本次构建、测试 PDF 和独立的 `home`。只使用合成数据或明确用于测试的文件。
- 保留正常的 `hreader.app`，另复制一份 `HReaderQA.app`。测试副本使用不同的 bundle ID，避免 macOS 把启动请求交给已经打开的正式 H-Reader。
- 测试副本的入口是一个很小的启动器。它只在自己的进程中设置 `HOME` 和工作目录，再通过 `execv` 换成刚编译的 H-Reader。只给终端命令设置 `HOME`，再通过 Finder 或 Launch Services 打开应用，无法可靠地把该环境传给应用。
- 测试根目录为 `home/Library/Application Support/hreader/`。本机设置在 `config/`，供应商配置和明文 Key 在 `data/providers.json`，笔记、进度和聊天在 `data/hreader.db`，图片在 `data/assets/`。旧版 `home/.hreader/` 与 V1 的 `data/books/`、`data/library/` 仅作为迁移输入。WebView 和系统剪贴板仍使用 macOS 的服务。测试截图会更新当前系统剪贴板，因此只复制测试图片。

## 构建并启动

从仓库根目录执行。需要已安装项目的前端依赖、Go、Wails CLI 和 macOS 命令行编译工具。若本次修改了 Go 暴露给前端的方法，先按项目流程更新 Wails bindings。

下面的例子生成一页测试 PDF，并预置一个有历史消息的「原地问」会话。示例故意使用旧版配置和会话路径，以验证首次启动迁移。检查 `manifest.json` 的版本为 2，用 `sqlite3 -readonly` 检查测试数据库中的 `chat_sessions`、`chat_messages` 和 `inline_anchors`，原文件和 `backups/legacy/` 副本应保留。测试启动和回读历史时无需配置真实 API Key。

```sh
set -e
qa_root="$(mktemp -d /tmp/hreader-qa.XXXXXX)"
qa_bundle="$qa_root/HReaderQA.app"
qa_suffix="${qa_root##*.}"

python3 - "$qa_root" <<'PY'
import hashlib
import json
import sys
from pathlib import Path

root = Path(sys.argv[1])
books = root / "books"
books.mkdir()
config_dir = root / "home" / "Library" / "Application Support" / "hreader"
config_dir.mkdir(parents=True)
(config_dir / "config.json").write_text(json.dumps({"default_folder": str(books)}))

content = b"BT /F1 18 Tf 50 730 Td (H-Reader test paragraph) Tj ET"
objects = [
    b"<< /Type /Catalog /Pages 2 0 R >>",
    b"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
    b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] "
    b"/Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
    b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
    f"<< /Length {len(content)} >>\nstream\n".encode() + content + b"\nendstream",
]
pdf = bytearray(b"%PDF-1.4\n")
offsets = []
for index, obj in enumerate(objects, 1):
    offsets.append(len(pdf))
    pdf.extend(f"{index} 0 obj\n".encode() + obj + b"\nendobj\n")
xref = len(pdf)
pdf.extend(f"xref\n0 {len(objects) + 1}\n0000000000 65535 f \n".encode())
for offset in offsets:
    pdf.extend(f"{offset:010d} 00000 n \n".encode())
pdf.extend(
    f"trailer\n<< /Size {len(objects) + 1} /Root 1 0 R >>\n"
    f"startxref\n{xref}\n%%EOF\n".encode()
)
(books / "QA sample.pdf").write_bytes(pdf)

book_hash = hashlib.sha1(pdf).hexdigest()
sessions = config_dir / "chat_store" / "scopes" / "books" / book_hash / "inline_sessions"
sessions.mkdir(parents=True)
thread_id = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
(sessions / f"{thread_id}.json").write_text(json.dumps({
    "version": 1,
    "id": thread_id,
    "anchor": {"pageNum": 1, "x": 0.3, "y": 0.2, "quote": "H-Reader test paragraph"},
    "messages": [
        {"role": "user", "content": "Saved QA question", "created_at": "2026-01-01T00:00:00Z"},
        {"role": "assistant", "content": "Saved QA answer", "created_at": "2026-01-01T00:00:00Z"},
    ],
}))
PY

npm --prefix frontend run build
go build -tags production -o "$qa_root/hreader" .
wails3 task darwin:create:app:bundle BIN_DIR="$qa_root"
ditto "$qa_root/hreader.app" "$qa_bundle"
/usr/libexec/PlistBuddy -c "Set :CFBundleIdentifier site.kaede.hreader.qa.$qa_suffix" \
  "$qa_bundle/Contents/Info.plist"

cat > "$qa_root/launch.c" <<'C'
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>

int main(int argc, char **argv) {
    char home[1024], executable[1024];
    snprintf(home, sizeof(home), "%s/home", QA_ROOT);
    snprintf(executable, sizeof(executable), "%s/hreader", QA_ROOT);
    if (setenv("HOME", home, 1) != 0 || chdir(QA_ROOT) != 0) {
        perror("set up H-Reader QA environment");
        return 1;
    }
    execv(executable, argv);
    perror("launch H-Reader QA");
    return 1;
}
C

cc -DQA_ROOT="\"$qa_root\"" "$qa_root/launch.c" -o "$qa_bundle/Contents/MacOS/hreader"
codesign --force --deep --sign - "$qa_bundle"
codesign --verify --deep --strict "$qa_bundle"
printf '%s\n' "$qa_bundle"
```

## 操作与核对

1. 用当前环境提供的桌面操作工具打开输出的 `HReaderQA.app` 绝对路径。Codex 桌面环境中，使用 `cua.getApp(path)`。它会启动或选中这个独立应用，并返回初始界面。保留该应用句柄，后续用 `getAXState()` 读取界面、`click()` 单击或右键、`drag()` 拖选、`pressKey()` 发送按键。优先使用刚读到的控件编号。控件点不到时再截图定位，注意 Retina 截图像素和输入坐标可能是两种单位。
2. 跳过 API Key 引导，进入书架并打开 `QA sample.pdf`。例如，单击 💬 后检查弹窗是否显示 `Saved QA question` 和 `Saved QA answer`。收起弹窗后右键同一个标记，检查「删除原地问」是否出现。只检查菜单时无需执行删除。
3. 测截图时可先看右侧栏是否新增图片，再用 `⌘V` 检查系统剪贴板能否粘贴。也可以切到 macOS「预览」，用 `⌘N` 从剪贴板新建图像。整页和框选分别测一次。
4. 测重启时，从测试应用自己的菜单退出，然后重新打开同一个测试包，保留同一个临时目录。回到同一份 PDF，复核界面和磁盘。例如删除问答后，在测试数据库里确认对应会话、消息和锚点已删除，`change_log` 有删除记录，`notes.payload` 的正文保留且 `inlineConversationId` 已移除。原 JSON 应保持不变。
5. 涉及实际模型请求时，优先将测试供应商指向 `127.0.0.1` 的模拟接口，使用合成 Key 和示例消息。模拟服务可记录请求并按需发送流式分片。后端已有测试可参考 `services/chat/api_profiles_test.go` 和 `llmkit/stream_timeout_test.go`。测试完成后可停止本次启动的模拟服务，正式包仍使用项目的正常构建方式。
6. 报告时写清楚实际点了哪些控件、观察到了什么，以及哪些平台只做过编译。没有桌面操作能力时，可以做构建、自动测试和文件检查，并明确说明界面实测状态。
