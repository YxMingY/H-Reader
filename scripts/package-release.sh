#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'USAGE'
Usage: scripts/package-release.sh TAG PLATFORM ARCH [--format FORMAT]

  macos   arm64 | amd64 | universal   dmg, app.zip
  windows amd64                      exe, setup.exe
  linux   amd64                      deb, appimage
  updates all                        sign packaged Windows x64 and macOS arm64 updates

Omit --format to build both formats. Artifacts and SHA256SUMS.txt are
written to bin/releases/TAG/PLATFORM/ARCH/ relative to the repository.
See docs/packaging.md for build tool and Linux cross-compilation setup.
USAGE
}

fail() { printf 'Error: %s\n' "$*" >&2; exit 1; }
require() { command -v "$1" >/dev/null || fail "Missing tool: $1 (see docs/packaging.md)"; }

if [[ ${1:-} == --help ]]; then usage; exit 0; fi
if [[ $# != 3 && $# != 5 ]]; then usage >&2; exit 2; fi
tag=$1 platform=$2 arch=$3 format=all
if [[ $# == 5 ]]; then
  [[ $4 == --format && $5 != all ]] || fail 'Expected --format FORMAT'
  format=$5
fi
[[ $tag =~ ^[[:alnum:]][[:alnum:]._-]*$ ]] || fail "Invalid release tag: $tag"

case "$platform/$arch" in
  macos/arm64|macos/amd64|macos/universal) formats='dmg app.zip' ;;
  windows/amd64) formats='exe setup.exe' ;;
  updates/all) formats='' ;;
  linux/amd64) formats='deb appimage' ;;
  *) fail "Unsupported platform/architecture: $platform/$arch" ;;
esac
[[ $format =~ ^[a-z.]+$ ]] || fail "Invalid format: $format"
case " $formats all " in
  *" $format "*) ;;
  *) fail "Unsupported format for $platform: $format" ;;
esac
wants() { [[ $format == all || $format == "$1" ]]; }

for tool in git go npm wails3 tar file; do require "$tool"; done
if command -v sha256sum >/dev/null; then
  sha256() { sha256sum "$@"; }
else
  require shasum
  sha256() { shasum -a 256 "$@"; }
fi

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
commit=$(git -C "$repo" rev-parse --quiet --verify "refs/tags/$tag^{commit}") ||
  fail "Git tag not found: $tag"
cd "$repo"
release_args=()
mac_tags=production
embed_sparkle=0
ldflags='-w -s'
if [[ $platform != linux && $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[[:alnum:].-]+)?$ ]] &&
   git cat-file -e "$commit:services/update/update.go" 2>/dev/null; then
  version=${tag#v}
  build=${HREADER_BUILD:-$(git rev-list --count "$commit")}
  keydir=${HREADER_KEY_DIR:-$HOME/.config/hreader-release}
  [[ $keydir == /* ]] || fail 'HREADER_KEY_DIR must be absolute'
  pub='' sparkle=''
  if [[ -f "$keydir/public.key" ]]; then pub=$(cat "$keydir/public.key"); fi
  if [[ -f "$keydir/sparkle.pub" ]]; then sparkle=$(cat "$keydir/sparkle.pub"); fi
  release_args=("$version" "$build" "$commit" "$pub" "$sparkle")
  go run ./scripts/release check . "${release_args[@]}"
  ldflags+=" -X hreader/services/update.Version=$version -X hreader/services/update.Build=$build"
  ldflags+=" -X hreader/services/update.PublicKey=$pub"
fi
if [[ $platform == updates ]]; then
  [[ ${#release_args[@]} == 5 && -n $pub && -n $sparkle ]] ||
    fail 'Signing requires an update-enabled vX.Y.Z tag and both public keys'
  [[ -n ${HREADER_BUILD:-} || $(git rev-parse --is-shallow-repository) == false ]] ||
    fail 'Set HREADER_BUILD explicitly for a shallow clone'
  require sign_update
  exec go run ./scripts/release publish "$repo/bin/releases/$tag" "${release_args[@]}"
fi
host=$(uname -s)
case "$platform" in
  macos)
    [[ $host == Darwin ]] || fail 'macOS packaging requires macOS'
    for tool in ditto codesign lipo; do require "$tool"; done
    if wants dmg; then require hdiutil; fi
    ;;
  windows)
    if wants setup.exe; then require makensis; fi
    ;;
  linux)
    if [[ $host != Linux || $(uname -m) != x86_64 ]]; then
      [[ -n ${HREADER_LINUX_CC:-} ]] ||
        fail 'Set HREADER_LINUX_CC to an x86-64 Linux cross-compiler wrapper'
      [[ -n ${HREADER_LINUX_PKG_CONFIG:-} ]] ||
        fail 'Set HREADER_LINUX_PKG_CONFIG to a Linux sysroot pkg-config wrapper'
    fi
    require "${HREADER_LINUX_CC:-cc}"
    require "${HREADER_LINUX_PKG_CONFIG:-pkg-config}"
    "${HREADER_LINUX_PKG_CONFIG:-pkg-config}" --print-errors --exists gtk+-3.0 webkit2gtk-4.1 ||
      fail 'GTK 3 and WebKitGTK 4.1 development libraries are required'
    if wants deb; then
      require ar
      require objdump
      [[ $tag =~ ^v?[0-9]+\.[0-9]+\.[0-9]+(-[[:alnum:]][[:alnum:].-]*)?$ ]] ||
        fail 'DEB packaging requires a version tag such as v1.0.1-beta.20261129.1'
    fi
    if wants appimage; then
      for tool in python3 mksquashfs unsquashfs; do require "$tool"; done
      runtime=${HREADER_APPIMAGE_RUNTIME:-}
      [[ $runtime == /* && -f $runtime ]] || fail 'Set HREADER_APPIMAGE_RUNTIME to the absolute path to runtime-x86_64'
      [[ ${HREADER_APPIMAGE_RUNTIME_SHA256:-} =~ ^[0-9a-f]{64}$ ]] ||
        fail 'Set HREADER_APPIMAGE_RUNTIME_SHA256 to the upstream runtime checksum'
      runtime_digest=$(sha256 "$runtime")
      [[ ${runtime_digest%% *} == "$HREADER_APPIMAGE_RUNTIME_SHA256" ]] ||
        fail 'AppImage runtime SHA-256 mismatch'
    fi
    ;;
esac

output_parent="$repo/bin/releases/$tag/$platform"
output="$output_parent/$arch"
mkdir -p "$output_parent"
[[ ! -e $output ]] || fail "Output already exists: $output"
lock="$output_parent/.$arch.lock"
mkdir "$lock" || fail "Another build holds $lock"
work=
staging=
cleanup() {
  if [[ -n $work ]]; then rm -rf "$work"; fi
  if [[ -n $staging ]]; then rm -rf "$staging"; fi
  rmdir "$lock"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
[[ ! -e $output ]] || fail "Output already exists: $output"
work=$(mktemp -d "${TMPDIR:-/tmp}/hreader-package.XXXXXX")
staging=$(mktemp -d "$output_parent/.$arch.XXXXXX")
mkdir -p "$work/src/bin"
git -C "$repo" archive "$commit" | tar -xf - -C "$work/src"
cd "$work/src"
printf 'Building %s (%s) for %s/%s\n' "$tag" "${commit:0:12}" "$platform" "$arch"
if [[ ${#release_args[@]} == 5 ]]; then
  numeric=${version%%-*}
  if [[ $platform == macos ]]; then
    plist=build/darwin/Info.plist
    /usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString $numeric" \
      -c "Set :CFBundleVersion $build" -c "Set :CFBundleGetInfoString H-Reader $version" "$plist"
    if [[ -n $sparkle ]]; then
      if [[ $arch == arm64 && -n $pub && -f scripts/prepare-sparkle.sh ]]; then
        bash scripts/prepare-sparkle.sh
        mac_tags=production,sparkle
        embed_sparkle=1
        ldflags+=" -extldflags=-Wl,-rpath,@executable_path/../Frameworks"
      fi
      /usr/libexec/PlistBuddy -c "Add :SUPublicEDKey string $sparkle" "$plist"
    fi
  elif [[ $platform == windows ]]; then
    (cd "$repo" && go run ./scripts/release windows "$work/src/build/windows/info.json" "${release_args[@]}")
  fi
fi
npm --prefix frontend ci --no-audit --no-fund
npm --prefix frontend run build

build_macos_binary() {
  CGO_ENABLED=1 GOOS=darwin GOARCH="$1" MACOSX_DEPLOYMENT_TARGET=12.0 \
    go build -tags "$mac_tags" -trimpath -buildvcs=false -ldflags="$ldflags" -o "$2" .
}

package_macos() {
  local label=$arch app stage prefix
  if [[ $arch == universal ]]; then
    build_macos_binary arm64 bin/hreader-arm64
    build_macos_binary amd64 bin/hreader-amd64
    lipo -create bin/hreader-arm64 bin/hreader-amd64 -output bin/hreader
    lipo bin/hreader -verify_arch arm64 x86_64
  else
    build_macos_binary "$arch" bin/hreader
    if [[ $arch == amd64 ]]; then label=x86_64; fi
    [[ $(lipo -archs bin/hreader) == "$label" ]] || fail 'Unexpected macOS binary architecture'
  fi
  wails3 task darwin:create:app:bundle SPARKLE="$embed_sparkle"
  stage="$work/dmg"
  app="$stage/H-Reader.app"
  prefix="$staging/H-Reader-$tag-macOS-$label"
  mkdir "$stage"
  ditto bin/hreader.app "$app"
  codesign --verify --deep --strict "$app"
  if wants dmg; then
    ln -s /Applications "$stage/Applications"
    hdiutil create -volname H-Reader -srcfolder "$stage" -format UDZO "$prefix.dmg"
    hdiutil verify "$prefix.dmg"
  fi
  if wants app.zip; then
    ditto -c -k --sequesterRsrc --keepParent "$app" "$prefix.app.zip"
    ditto -x -k "$prefix.app.zip" "$work/unpacked"
    codesign --verify --deep --strict "$work/unpacked/H-Reader.app"
    cmp "$app/Contents/MacOS/hreader" "$work/unpacked/H-Reader.app/Contents/MacOS/hreader"
  fi
}

package_windows() {
  local prefix="$staging/H-Reader-$tag-Windows-x64"
  wails3 generate syso -arch amd64 -icon build/windows/icon.ico \
    -manifest build/windows/wails.exe.manifest -info build/windows/info.json -out wails_windows_amd64.syso
  GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -tags production -trimpath \
    -buildvcs=false -ldflags="$ldflags -H windowsgui" -o bin/hreader.exe .
  file bin/hreader.exe | grep -q 'PE32+.*x86-64' || fail 'Unexpected Windows binary architecture'
  if wants exe; then cp bin/hreader.exe "$prefix.exe"; fi
  if wants setup.exe; then
    local binary="$PWD/bin/hreader.exe"
    wails3 generate webview2bootstrapper -dir "$PWD/build/windows/nsis"
    if [[ ${#release_args[@]} == 5 ]]; then
      set -- "-DINFO_PRODUCTVERSION=$version" "-DHREADER_FILE_VERSION=$numeric.$build"
    fi
    (cd build/windows/nsis && makensis "$@" "-DARG_WAILS_AMD64_BINARY=$binary" project.nsi)
    file bin/hreader-amd64-installer.exe | grep -qi 'Nullsoft Installer' ||
      fail 'Expected an NSIS installer'
    cp bin/hreader-amd64-installer.exe "$prefix-Setup.exe"
  fi
}

package_deb() {
  local version=${tag#v} glibc
  version=${version/-/\~}
  glibc=$(objdump -p bin/hreader | awk '$NF ~ /^GLIBC_[0-9]+(\.[0-9]+)+$/ {
    sub(/^GLIBC_/, "", $NF); print $NF
  }' | sort -V | tail -1)
  [[ -n $glibc ]] || fail 'Could not determine minimum glibc version from the ELF'
  # Keep the tagged project's layout and use the dependencies of the GTK 3 build.
  awk -v version="$version" -v glibc="$glibc" '
    /^version: / { print "version: \"" version "\""; next }
    /^depends:$/ { print; print "  - libc6 (>= " glibc ")"; next }
    /^  - libgtk-4-1$/ { print "  - libgtk-3-0"; next }
    /^  - libwebkitgtk-6.0-4$/ { print "  - libwebkit2gtk-4.1-0"; next }
    { print }
  ' build/linux/nfpm/nfpm.yaml > "$work/nfpm.yaml"
  local maintainer_name maintainer_email control
  maintainer_name=$(git -C "$repo" show -s --format=%an "$commit")
  maintainer_email=$(git -C "$repo" show -s --format=%ae "$commit")
  GIT_COMMITTER_NAME="$maintainer_name" GIT_COMMITTER_EMAIL="$maintainer_email" GOARCH=amd64 \
    wails3 tool package -name hreader -format deb -config "$work/nfpm.yaml" -out "$work"
  control=$(ar -p "$work/hreader.deb" control.tar.gz | tar -xOf - ./control)
  grep -Fqx "Version: $version-1" <<< "$control" || fail 'Unexpected DEB version'
  grep -qx 'Architecture: amd64' <<< "$control" || fail 'Unexpected DEB architecture'
  grep -q '^Depends:.*libgtk-3-0.*libwebkit2gtk-4.1-0' <<< "$control" || fail 'Unexpected DEB dependencies'
  ar -p "$work/hreader.deb" data.tar.gz | tar -xOf - ./usr/local/bin/hreader | cmp - bin/hreader
  cp "$work/hreader.deb" "$staging/H-Reader-$tag-Linux-amd64.deb"
}

package_appimage() {
  local appdir="$work/H-Reader.AppDir" artifact offset
  artifact="$staging/H-Reader-$tag-Linux-x86_64.AppImage"
  offset=$(wc -c < "$runtime" | tr -d ' ')
  python3 - "$runtime" "$offset" <<'PY'
import struct
import sys
with open(sys.argv[1], 'rb') as runtime:
    header = runtime.read(64)
if (header[:6] != b'\x7fELF\x02\x01' or header[8:11] != b'AI\x02'
        or struct.unpack_from('<H', header, 18)[0] != 62):
    sys.exit('Expected an x86-64 AppImage Type 2 runtime')
table = struct.unpack_from('<Q', header, 40)[0]
size, count = struct.unpack_from('<HH', header, 58)
if table + size * count != int(sys.argv[2]):
    sys.exit('Unexpected AppImage runtime length')
PY
  mkdir -p "$appdir/usr/bin"
  install -m 755 bin/hreader "$appdir/usr/bin/hreader"
  install -m 644 build/linux/hreader.desktop "$appdir/hreader.desktop"
  install -m 644 build/appicon.png "$appdir/hreader.png"
  ln -s hreader.png "$appdir/.DirIcon"
  cat > "$appdir/AppRun" <<'SH'
#!/bin/sh
appdir="${APPDIR:-$(dirname -- "$0")}"
exec "$appdir/usr/bin/hreader" "$@"
SH
  chmod 755 "$appdir/AppRun"
  mksquashfs "$appdir" "$work/payload.squashfs" -noappend -all-root -no-xattrs -comp gzip -no-progress
  cat "$runtime" "$work/payload.squashfs" > "$artifact"
  chmod 755 "$artifact"
  unsquashfs -cat -offset "$offset" "$artifact" usr/bin/hreader | cmp - bin/hreader
  unsquashfs -cat -offset "$offset" "$artifact" AppRun | sh -n
}

package_linux() {
  GOOS=linux GOARCH=amd64 CGO_ENABLED=1 CC="${HREADER_LINUX_CC:-cc}" \
    PKG_CONFIG="${HREADER_LINUX_PKG_CONFIG:-pkg-config}" go build -tags production \
    -trimpath -buildvcs=false -ldflags='-w -s' -o bin/hreader .
  file bin/hreader | grep -q 'ELF 64-bit.*x86-64' || fail 'Unexpected Linux binary architecture'
  wails3 generate .desktop -name H-Reader -exec hreader -icon hreader \
    -categories 'Office;Viewer;' -outputfile build/linux/hreader.desktop
  if wants deb; then package_deb; fi
  if wants appimage; then package_appimage; fi
}

"package_$platform"
(cd "$staging" && sha256 H-Reader-* > SHA256SUMS.txt && sha256 -c SHA256SUMS.txt)
if [[ ${#release_args[@]} == 5 ]]; then
  (cd "$repo" && go run ./scripts/release record "$staging" "${release_args[@]}")
fi
mv "$staging" "$output"
staging=
printf 'Artifacts: %s\n' "$output"
