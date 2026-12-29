# H-Reader 桌面打包指南

先从下表选择交付格式，再到对应平台查看命令。除非特别说明，命令从仓库根目录执行。Windows 和 Linux 示例使用 x64。

| 交付格式 | 用户怎么使用 | 打包环境 |
| --- | --- | --- |
| [Windows](#windows) 便携版 `.exe` | 下载后直接启动 | Windows，或从 macOS／Linux 交叉编译 |
| Windows `Setup.exe` | 运行安装向导，可在系统中卸载 | Windows、macOS 或 Linux，另需 NSIS |
| [macOS](#macos) `.app.zip` | 在 Finder 中双击。作为附件分发时先压缩为 ZIP | macOS，需 Xcode 命令行工具 |
| macOS `.dmg` | 打开磁盘映像，将应用拖入「应用程序」 | macOS |
| [Linux](#linux) `.deb` | 在 Ubuntu／Debian 上用 APT 安装 | Linux，或交叉编译 ELF 后用 Wails 打包 |
| Linux `.AppImage` | 添加执行权限后运行 | 与目标架构匹配的 Linux 环境 |

## 默认发布

在本项目中，「发布」默认生成 Apple 芯片版（macOS arm64）DMG 和 Windows x64 安装程序（Setup.exe）。将这两份安装包都上传到 GitHub 和 Gitee 上同一版本标签的 Release，并在两个发行页确认附件可下载。

上传或更新 GitHub、Gitee 的 Release 附件时，统一使用 Codex 的侧栏浏览器，在发行页完成操作并核对附件。

### 发布说明标准

每次发布或修订发布说明时，按以下流程执行：

1. 确定上一版本标签与本次标签，对照该范围内的全部提交、合并的 PR 和实际代码改动整理更新，不能只依赖提交标题或自动生成的摘要。先核对，避免遗漏功能或把改动描述成未实现的功能。
2. 面向用户描述实际变化，按“书库管理”“AI 问答”“PDF 阅读与标注”“界面与兼容性”分类；没有内容的分类省略。
3. 重要改动附原始 PR 链接，并核对 PR 作者。经过兼容调整或重新整合的 PR，应如实注明，不描述为原样合并。GitHub 和 Gitee 均使用原始 PR 的完整链接，不能将两站同号 PR 视为同一个。
4. 对照提交记录和 PR 作者核对贡献者账号。“特别感谢”仅列外部贡献者及其贡献，不列项目维护者本人（本项目为 `@YxMingY`）；维护者的贡献保留在完整提交记录中。没有外部贡献者时省略致谢，不公布提交邮箱，不凭空推断账号。
5. 附上一版本到本版本的完整比较链接、安装包对应的构建标签与 commit、下载文件名和 SHA-256 校验说明。构建 commit 保留一处即可，不必为每条更新堆叠 commit。
6. 如实列出验证范围，区分自动测试、编译或包结构检查与实际安装、桌面交互测试；注明未验证的平台和已知限制，以及签名、公证情况。
7. 同步更新 GitHub 和 Gitee，保存后核对正文、PR 链接、致谢、版本比较范围、预发布状态及附件。只修订发布说明时，不移动标签、不重新打包、不替换安装包或校验文件，也不改变预发布状态。

推荐结构为：版本简介与预发布说明 → 分类更新内容 → 重要 PR → 特别感谢（如有）→ 完整变更 → 下载与验证。完整变更链接应明确标注目标平台；两站可共用已核对的 GitHub 比较链接。

## 更新包签名

需要支持应用内更新的版本，在构建前按[更新发布指南](auto-update.md)配置两套公钥。保留 macOS 的 app.zip，并在两个平台打包完成后执行 `./scripts/package-release.sh "$tag" updates all`。普通打包无需私钥。

## 用脚本打包

```sh
./scripts/package-release.sh v1.0.1-beta.20261129.1 macos arm64
./scripts/package-release.sh v1.0.1-beta.20261129.1 windows amd64
./scripts/package-release.sh v1.0.1-beta.20261129.1 linux amd64
```

脚本从本地 Git 标签导出源码到临时目录，用标签里的锁文件执行 `npm ci` 并重新构建前端。成功后，包和 `SHA256SUMS.txt` 一起写入 `bin/releases/<标签>/<平台>/<架构>/`。同一路径已有产物时，先把原目录移到别处再重新打包。脚本会在输出前校验附件，无需更改工作区的源码或标签。

| 平台 | 架构 | 默认产物 | 用 `--format` 只建一个 |
| --- | --- | --- | --- |
| `macos` | `arm64`、`amd64`、`universal` | DMG 和应用 ZIP | `dmg`、`app.zip` |
| `windows` | `amd64` | 便携版 EXE 和 NSIS 安装器 | `exe`、`setup.exe` |
| `linux` | `amd64` | DEB 和 AppImage | `deb`、`appimage` |

例如，只生成 Intel Mac 的应用 ZIP 便可省去 DMG 所需的磁盘映像服务：

```sh
./scripts/package-release.sh v1.0.1-beta.20261129.1 macos amd64 --format app.zip
cd bin/releases/v1.0.1-beta.20261129.1/macos/amd64
shasum -a 256 -c SHA256SUMS.txt  # macOS
# Linux 上也可以运行 sha256sum -c SHA256SUMS.txt
```

用 `v1.0.1-beta.20261129.1` 已在 Apple Silicon Mac 上跑通上述五种平台与架构组合，十份产物均通过 SHA-256 复核。也验证了 `--format app.zip` 只输出一个包。Windows 和 Linux 是交叉构建，验证范围包含包的结构及架构，安装和桌面启动仍待实测。

### 首次准备

1. 在 macOS 或 Linux 上准备 Bash、Git、Go（版本见 `go.mod`）、与标签匹配的 Wails CLI，以及 Node.js 和 npm。目标标签必须存在于本地。工作环境需能访问 Go 模块源和 npm 注册表，或者提前准备好对应版本的缓存。网络不稳定时，可配置可用的 npm 镜像，完整的包仍由锁文件校验。
2. **打包 macOS**须在 macOS 上执行，并配置 Xcode 命令行工具。如果是受限环境，为 `hdiutil` 提供访问磁盘映像服务的权限。应用使用仓库的默认 ad-hoc 签名。
3. **打包 Windows**可从 macOS 或 Linux 交叉编译。生成 NSIS 安装器时，把 `makensis` 加入 `PATH`。若仅解压了 NSIS 工具包，还要把 `NSISDIR` 指向对应的 `share/nsis`。便携版只需编译工具，无需 NSIS。
4. **打包 Linux**时，Debian／Ubuntu x64 构建机需要 C 编译器、`pkg-config`、`libgtk-3-dev` 和 `libwebkit2gtk-4.1-dev`。打包 DEB 还要有 `ar` 和 `objdump`（Linux 上通常由 `binutils` 提供）。脚本根据 ELF 的符号版本填写 glibc 最低依赖。从 Mac 交叉构建时，按下面的步骤配置 Linux sysroot。
5. **生成 AppImage**还需要 Python 3、`mksquashfs`、`unsquashfs` 和已校验的官方 x86-64 Type 2 运行时。macOS 可用 Homebrew 的 `squashfs`，Debian／Ubuntu 可用 `squashfs-tools`。把下面两项放进构建机的 shell 环境。使用 `continuous` 下载时，每次更换运行时都要从上游发行页重新核对 SHA-256。[AppImage Type 2 运行时](https://github.com/AppImage/type2-runtime/releases)

```sh
export HREADER_APPIMAGE_RUNTIME=/absolute/path/to/runtime-x86_64
export HREADER_APPIMAGE_RUNTIME_SHA256="替换为上游公布的64位十六进制SHA-256"
```

如果在 macOS 上只解包了 SquashFS 的 Homebrew bottle，建议给两个工具各建一个包装脚本，在脚本内部设置 `DYLD_LIBRARY_PATH` 后再执行真实工具。只在调用打包脚本前导出该变量，经过 macOS 系统程序时可能被清除。本次验证用下列包装方式解决了 LZO 符号加载错误。将包装目录放到 `PATH` 前面，`unsquashfs` 使用对应的同名二进制。

```sh
#!/bin/sh
export DYLD_LIBRARY_PATH="/absolute/path/to/lzo/lib:/opt/homebrew/opt/lz4/lib:/opt/homebrew/opt/xz/lib:/opt/homebrew/opt/zstd/lib"
exec /absolute/path/to/squashfs/bin/mksquashfs "$@"
```

### 在 macOS 上准备 Linux x64 交叉编译

在 Debian Bookworm x64 构建机或容器中，用 APT 安装 `libc6-dev`、`linux-libc-dev`、`libgtk-3-dev` 和 `libwebkit2gtk-4.1-dev`，连同它们的依赖。将该环境的 `/usr/include`、`/usr/lib`、`/usr/share/pkgconfig` 和 `/lib` 中的构建文件及库复制到 Mac 的临时或专用 sysroot，保持目录层级和符号链接。指向绝对路径的库链接应改为 sysroot 内的相对链接，避免解析到 macOS 本机路径。在 Mac 上安装 Zig 和 pkgconf，然后准备两个可执行脚本。

编译器包装脚本（例如 `linux-cc`）：

```sh
#!/bin/sh
exec /absolute/path/to/zig cc -target x86_64-linux-gnu.2.36 "$@"
```

pkg-config 包装脚本（例如 `linux-pkg-config`）：

```sh
#!/bin/sh
export 但是PKG_CONFIG_SYSROOT_DIR=/absolute/path/to/debian-sysroot
export PKG_CONFIG_LIBDIR="$PKG_CONFIG_SYSROOT_DIR/usr/lib/x86_64-linux-gnu/pkgconfig:$PKG_CONFIG_SYSROOT_DIR/usr/share/pkgconfig"
exec /absolute/path/to/pkgconf "$@"
```

给两个包装脚本执行权限，并把下面两项加入构建环境。第一条检查会验证 GTK 和 WebKitGTK 的 pkg-config 路径，交叉编译会继续检查头文件和库能否链接。

```sh
export HREADER_LINUX_CC=/absolute/path/to/linux-cc
export HREADER_LINUX_PKG_CONFIG=/absolute/path/to/linux-pkg-config
"$HREADER_LINUX_PKG_CONFIG" --print-errors --exists gtk+-3.0 webkit2gtk-4.1
```

## 手工打包

日常发布可以直接用上面的脚本。想了解每个包是怎么生成的，或只想重跑其中一步，就按下面对应平台的步骤操作。

1. 在终端进入 H-Reader 的源码目录，也就是能看到 `go.mod`、`Taskfile.yml` 和 `frontend/` 的地方。以下命令都从这里运行，除非步骤中另有说明。
2. 准备 Go、Node.js／npm 和 Wails CLI。要打包某个已发布的版本，先准备该 Git 标签对应的源码副本。手工任务使用你当前目录里的源码。
3. 到 `bin/` 找生成的文件。继续构建另一种芯片或平台前，先把需要保留的文件移到单独的目录，避免同名文件被覆盖。

## Windows

**用哪台电脑？** 便携版和安装器都可以在 Mac 或 Linux 上为 Windows x64 构建。示例命令使用 Bash。

### 便携版 EXE

在源码目录运行：

```sh
wails3 task windows:build ARCH=amd64 CGO_ENABLED=0
```

完成后，`bin/hreader.exe` 就是便携版。将它复制到 Windows 电脑后可以直接双击。用 `file bin/hreader.exe` 检查时，x64 程序应显示为 `PE32+` 和 `x86-64`。构建任务会同时处理前端、图标和 Windows 版本信息。 [Windows Taskfile](../build/windows/Taskfile.yml)

启动需要 Windows 上的 WebView2 Runtime。如果目标机器上缺少它，先安装运行时。 [Microsoft WebView2 分发文档](https://learn.microsoft.com/en-us/microsoft-edge/webview2/concepts/distribution)

### NSIS 安装器

1. 准备 NSIS，在终端运行 `makensis -VERSION`。看到版本号后继续。
2. 在源码目录运行下面的命令。它会先构建 Windows 程序，再用 NSIS 把程序和 WebView2 引导程序装进安装器。

```sh
wails3 task windows:package ARCH=amd64 CGO_ENABLED=0
```

生成的 `bin/hreader-amd64-installer.exe` 可以重命名为带版本号的 `Setup.exe`。在 Windows 上运行它会打开安装向导。缺少 WebView2 Runtime 时，引导程序会联网安装。 [NSIS 配置](../build/windows/nsis/project.nsi) · [Microsoft WebView2 分发文档](https://learn.microsoft.com/en-us/microsoft-edge/webview2/concepts/distribution)

安装器外壳可能显示为 `PE32` 和 `Intel 80386`。判断安装进去的是不是 x64 程序，要检查里面使用的 `bin/hreader.exe`。完整验证还包括在 Windows 上安装、启动和卸载。

#### 覆盖升级与目录识别

先退出 H-Reader，再直接运行新版安装包。安装向导会预填旧目录，仍可手动修改。命令行显式指定的 `/D=` 优先。安装器按顺序检查 64 位卸载项中的 `InstallLocation`、旧版的 `DisplayIcon` 和带双引号的 `UninstallString`。仅复用包含 `hreader.exe` 的盘符绝对路径，跳过盘符根目录。没有匹配项时使用原来的 Program Files 默认目录。安装完成后将实际目录写入 `InstallLocation`。

在隔离的 Windows x64 测试机上验证，使用独立的应用专用目录。现有卸载程序会递归删除安装目录，切勿选择包含其他文件的共享目录。

1. 首次安装时确认默认目录，用旧版安装包安装到含中文和空格的目录，如 `C:\QA\阅读 测试\HReader`。
2. 打开新版安装向导，确认预填旧目录。取消后，在测试机的 `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\xMing KaedeHReader` 下临时移除 `DisplayIcon`，再次打开向导，确认仍可通过卸载命令找回目录。
3. 完成覆盖安装，核对 `InstallLocation`、快捷方式目标和启动后的版本。再次运行安装包，确认仍指向同一目录。
4. 退出应用，临时重命名测试目录，确认向导回到默认路径。取消安装并恢复目录，再验证卸载。

<details>
<summary>已有 EXE，怎样只重做安装器？</summary>

在源码目录运行下面的命令。`repo_root` 记录当前目录，方便切到 NSIS 脚本目录后仍能找到 EXE：

```sh
repo_root="$PWD"
wails3 generate webview2bootstrapper -dir "$repo_root/build/windows/nsis"
(
  cd "$repo_root/build/windows/nsis"
  makensis "-DARG_WAILS_AMD64_BINARY=$repo_root/bin/hreader.exe" project.nsi
)
```

如果使用临时解压的 NSIS 工具，把 `NSISDIR` 指向它的 `share/nsis` 目录。本次发布是在 Mac 上把校验过的 Homebrew NSIS 3.13 工具解包后运行的。

</details>

## macOS

**用哪台电脑？** 在 Mac 上构建，需要 Xcode 命令行工具。Apple Silicon 是 M 系列芯片，构建参数用 `arm64`。Intel 的构建参数用 `amd64`，产物名和 `lipo` 输出用 `x86_64`。

### 第一步：生成应用

根据要交付给谁，**只选择下列一条命令**：

```sh
wails3 task darwin:package ARCH=arm64    # Apple Silicon
wails3 task darwin:package ARCH=amd64    # Intel
wails3 task darwin:package:universal     # 两种芯片都能用
```

三条命令的输出都叫 `bin/hreader.app`。它在 Finder 中看起来是一个应用图标，在终端中则是包含程序、图标和配置的目录。要打包另一种芯片，先把当前应用打成 ZIP 或 DMG，再运行下一条构建命令。 [macOS Taskfile](../build/darwin/Taskfile.yml)

在继续之前，可以看它包含哪些架构，以及签名是否完整：

```sh
lipo -archs bin/hreader.app/Contents/MacOS/hreader
codesign --verify --deep --strict bin/hreader.app
```

### 第二步：把应用做成 ZIP 或 DMG

**ZIP** 适合直接下载和解压。下面以 Apple Silicon 为例，Intel 版请将文件名里的 `arm64` 改成 `x86_64`：

```sh
ditto -c -k --sequesterRsrc --keepParent bin/hreader.app bin/H-Reader-macOS-arm64.app.zip
```

生成的 ZIP 解压后应看到 `hreader.app`。可对解压出来的应用再次运行上面的 `lipo` 和 `codesign` 检查。

**DMG** 打开后是一个虚拟磁盘。先把应用和「应用程序」快捷入口放到一个临时目录，再把该目录做成磁盘映像：

```sh
stage="$(mktemp -d /tmp/hreader-dmg.XXXXXX)"
ditto bin/hreader.app "$stage/H-Reader.app"
ln -s /Applications "$stage/Applications"
hdiutil create -volname H-Reader -srcfolder "$stage" -format UDZO bin/H-Reader-macOS-arm64.dmg
hdiutil verify bin/H-Reader-macOS-arm64.dmg
```

完成后，`bin/H-Reader-macOS-arm64.dmg` 就是可交付文件。Intel 版同样把文件名里的架构改成 `x86_64`。如果 `hdiutil` 报「设备未配置」，检查当前终端是否可以访问 macOS 磁盘映像服务。项目的带背景 DMG 任务还需要额外的背景图，以上命令用的是标准拖拽安装盘。

<details>
<summary>本次发布如何复用现有二进制？</summary>

发布 `v1.0.1-beta.20261129.1` 时，两个芯片的生产程序已经分别编译好。我们复制通用 `H-Reader.app`，在每个副本中用 `install -m 755` 将对应的单架构程序放到 `Contents/MacOS/hreader`，再用 `codesign --force --deep --sign -` 重新签名。然后用上面的 `ditto` 和 `hdiutil` 命令生成 ZIP 和 DMG。

如果绕过 Wails 任务直接用 Go 编译，Apple Silicon 和 Intel 分别设置 `GOARCH=arm64` 和 `GOARCH=amd64`，同时设置 `CGO_ENABLED=1` 和 `MACOSX_DEPLOYMENT_TARGET=12.0`，再执行 `go build -tags production -trimpath`。遗漏 CGO 会让 Intel 构建找不到 Wails 的原生窗口实现。

</details>

### 体积和验证结果

| 芯片 | DMG | 应用 ZIP |
| --- | ---: | ---: |
| Apple Silicon（arm64） | 32.0 MiB | 28.3 MiB |
| Intel（x86_64） | 33.4 MiB | 29.6 MiB |
| 通用版 | 65.0 MiB | 57.8 MiB（本地对照） |

单架构 DMG 相比通用版小约 49%–51%。两种芯片上，ZIP 又比对应的 DMG 小约 4 MiB。通用二进制包含两个架构的程序和各自嵌入的前端资源及离线词典，体积因此接近两份单架构程序的总和。

两个单架构 DMG 均通过 `hdiutil verify`。打包前确认了架构和应用签名，ZIP 解压后也通过了同样的校验，且可执行文件与打包前逐字节一致。GitHub 上四份单架构附件的 SHA-256 与本地一致，两站均保留通用 DMG。此次未从这些新附件安装并启动应用。[GitHub 发行页](https://github.com/YxMingY/H-Reader/releases/tag/v1.0.1-beta.20261129.1) · [Gitee 发行页](https://gitee.com/xming-kaede/hreader/releases/tag/v1.0.1-beta.20261129.1)

本次应用使用 ad-hoc 临时签名，未经 Apple 公证。公开分发所需的 Developer ID 签名和公证须另行配置。需要验证 Finder 启动和 PDF 交互时，按仓库 [AGENTS.md](../AGENTS.md) 使用隔离的 QA 应用。[Apple 公证指南](https://developer.apple.com/documentation/security/notarizing-macos-software-before-distribution)

## Linux

**用哪台电脑？** 手工打包先用 x64 Linux 电脑。手头只有 Mac 时，建议按前面的交叉编译准备使用打包脚本，复杂的工具路径由脚本统一处理。

### DEB 安装包

DEB 适合 Ubuntu 和 Debian。打包分三步：

1. **编译程序。** 先确认构建机安装了 C 编译器、`pkg-config`、`libgtk-3-dev` 和 `libwebkit2gtk-4.1-dev`，再运行：

   ```sh
   pkg-config --exists gtk+-3.0 webkit2gtk-4.1
   wails3 task linux:build ARCH=amd64
   wails3 task linux:generate:dotdesktop
   ```

   这一步会得到 `bin/hreader` 和应用菜单用的 `build/linux/hreader.desktop`。第一条命令成功时通常没有输出。若它失败，先检查两个开发库是否齐全。

2. **填写软件包信息。** 把配置复制一份：

   ```sh
   cp build/linux/nfpm/nfpm.yaml bin/release-nfpm.yaml
   ```

   打开 `bin/release-nfpm.yaml`，填写 `version` 和 `maintainer`。例如版本可填 `1.0.1~beta.20261129.1`，模板会再追加修订号 `-1`。该模板的 `depends:` 原本写的是 GTK 4。这里用默认 GTK 3 构建，所以把该列表里的两个包名改成 `libgtk-3-0` 和 `libwebkit2gtk-4.1-0`。本次 beta 产物还声明了 `libc6 (>= 2.34)`，其他版本的最低 glibc 版本应以二进制实际要求为准。

3. **生成并检查。** 仍在源码目录运行：

   ```sh
   GOARCH=amd64 wails3 tool package -name hreader -format deb \
     -config bin/release-nfpm.yaml -out bin
   dpkg-deb -I bin/hreader.deb
   dpkg-deb -c bin/hreader.deb
   ```

   第一条命令生成 `bin/hreader.deb`。后两条分别显示版本、架构、依赖和包内文件。带桌面的 Ubuntu 或 Debian 可以用 `sudo apt install ./bin/hreader.deb` 实装检查。本次发布只核对了包结构和程序架构。 [DEB 配置模板](../build/linux/nfpm/nfpm.yaml) · [Ubuntu WebKitGTK 4.1](https://packages.ubuntu.com/noble/libwebkit2gtk-4.1-0)

### AppImage

AppImage 是单个可执行文件。用户下载后加上执行权限，就可以尝试运行。它仍可能依赖系统里的图形库。

在 x64 Linux 源码目录中，项目提供这条命令：

```sh
wails3 task linux:create:appimage ARCH=amd64
```

任务会构建程序，再调用 linuxdeploy。产物预期在 `bin/hreader.AppImage`。这个项目任务在该 beta 上尚未实测，已验证的打包方式是前面的发行脚本和下面折叠的 macOS 手工记录。 [AppImage 任务](../build/linux/Taskfile.yml) · [linuxdeploy 脚本](../build/linux/appimage/build.sh)

拿到文件后，在 Linux 上到文件所在目录运行：

```sh
chmod +x ./hreader.AppImage
./hreader.AppImage
```

如果报 FUSE 错误，先检查目标系统的 FUSE 兼容库。Ubuntu 24.04 上对应的包叫 `libfuse2t64`。也可以用 `--appimage-extract` 解包，再尝试运行 `squashfs-root/AppRun`。 [AppImage FUSE 文档](https://docs.appimage.org/user-guide/troubleshooting/fuse.html)

<details>
<summary>进阶记录：在 macOS 上手工组装 Linux x86-64 AppImage</summary>

`v1.0.1-beta.20261129.1` 复用了 DEB 构建产出的 Linux x86-64 ELF，并在 Apple Silicon Mac 上手工组装 AppImage Type 2。macOS 运行本机的 SquashFS 工具，Linux 版 Type 2 运行时作为文件前缀写进产物。[AppImage AppDir 结构](https://docs.appimage.org/packaging-guide/manual.html) · [官方 Type 2 运行时](https://github.com/AppImage/type2-runtime/releases)

1. 下载官方 `runtime-x86_64`，按发行页核对 SHA-256。本次使用 `continuous` 构建，对应的 SHA-256 为 `617aa77314d57c8b8e4fae9c3f0b35af7b30d5529cb69e98f64f92510ed98a46`。该下载地址会随上游更新，复现时要保留已校验的运行时文件。
2. 准备 macOS 版 `mksquashfs` 和 `unsquashfs`。本次从 Homebrew 配置的镜像下载 SquashFS 4.7.5 和 LZO 2.10 的 arm64 bottle，按 Homebrew 元数据校验后解包到临时目录。用 `otool -L` 检查工具依赖。直接运行解包的工具时，需要让 `DYLD_LIBRARY_PATH` 包含临时目录中的 LZO 库以及本机的 lz4、xz 和 zstd 库。这个设置仅用于运行构建工具。
3. 在空的临时目录中执行下面的命令。将三个输入路径替换为本次已构建并验证的 Linux 程序、生成的桌面文件和项目图标。若工具未加入 `PATH`，使用它们的绝对路径。

```sh
set -eu
linux_binary=/absolute/path/to/linux/amd64/hreader
desktop_file=/absolute/path/to/build/linux/hreader.desktop
icon_file=/absolute/path/to/build/appicon.png
runtime=/absolute/path/to/runtime-x86_64
appdir=H-Reader.AppDir
artifact=H-Reader-v1.0.1-beta.20261129.1-Linux-x86_64.AppImage

mkdir -p "$appdir/usr/bin"
install -m 755 "$linux_binary" "$appdir/usr/bin/hreader"
install -m 644 "$desktop_file" "$appdir/hreader.desktop"
install -m 644 "$icon_file" "$appdir/hreader.png"
ln -s hreader.png "$appdir/.DirIcon"
cat > "$appdir/AppRun" <<'SH'
#!/bin/sh
appdir="${APPDIR:-$(dirname -- "$0")}"
exec "$appdir/usr/bin/hreader" "$@"
SH
chmod 755 "$appdir/AppRun"

mksquashfs "$appdir" payload.squashfs -noappend -all-root -no-xattrs -comp gzip -no-progress
cat "$runtime" payload.squashfs > "$artifact"
chmod 755 "$artifact"

offset=$(wc -c < "$runtime" | tr -d ' ')
unsquashfs -ll -offset "$offset" "$artifact"
unsquashfs -cat -offset "$offset" "$artifact" usr/bin/hreader | cmp - "$linux_binary"
unsquashfs -cat -offset "$offset" "$artifact" AppRun | sh -n
file "$artifact"
shasum -a 256 "$artifact"
```

本次确认产物是 x86-64 ELF，文件头含 AppImage Type 2 标记，SquashFS 从 ELF 节表结束处的第 944632 字节偏移开始。包内 `AppRun` 可执行且通过 shell 语法检查，桌面文件和图标齐全，解包出的程序与 DEB 构建产出的 ELF 逐字节一致。产物约 25 MB，SHA-256 为 `39f53f64d998ece5fa85ff8d36ac509a103695a842faf54d62ee677459fe36ec`，与 GitHub 发行页附件一致。GitHub 和 Gitee 均已列出该附件。[GitHub 发行页](https://github.com/YxMingY/H-Reader/releases/tag/v1.0.1-beta.20261129.1) · [Gitee 发行页](https://gitee.com/xming-kaede/hreader/releases/tag/v1.0.1-beta.20261129.1)

这份 AppImage 使用宿主系统的 GTK 3 和 WebKitGTK 4.1。验证在 macOS 上通过静态检查和解包完成，Linux 桌面启动、FUSE 挂载和 PDF 交互仍待实测。

</details>
