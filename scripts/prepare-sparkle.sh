#!/usr/bin/env bash
# Run in the temporary release checkout, or explicitly for a tagged local build.
set -euo pipefail
version=2.11.1
digest=d1ab0b72bb04127d1bc3c530a65521a69399149c772d18937e4b5a18a73ade98
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
archive=${HREADER_SPARKLE_ARCHIVE:-"$work/Sparkle.tar.xz"}
if [[ -z ${HREADER_SPARKLE_ARCHIVE:-} ]]; then
  curl --fail --location --proto '=https' --retry 2 \
    "https://github.com/sparkle-project/Sparkle/releases/download/$version/Sparkle-$version.tar.xz" -o "$archive"
fi
actual=$(shasum -a 256 "$archive")
[[ ${actual%% *} == "$digest" ]] || { echo 'Invalid Sparkle archive' >&2; exit 1; }
dest=build/darwin/sparkle-sdk
mkdir -p "$dest"
tar -xf "$archive" -C "$work" Sparkle.framework LICENSE bin/sign_update
codesign --verify --deep --strict "$work/Sparkle.framework"
ditto "$work/Sparkle.framework" "$dest/Sparkle.framework"
cp "$work/LICENSE" "$dest/Sparkle-LICENSE.txt"
cp "$work/bin/sign_update" "$dest/sign_update"
