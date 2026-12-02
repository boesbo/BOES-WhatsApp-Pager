#!/bin/bash
set -euo pipefail

project="$(cd "$(dirname "$0")/.." && pwd)"
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
source="$stage/BOES-WhatsApp-Pager"
mkdir -p "$source" "$project/dist"
git -C "$project" archive HEAD | tar -xf - -C "$source"

if ! command -v go >/dev/null && [[ -x "$project/.build/toolchain/go/bin/go" ]]; then
    export PATH="$project/.build/toolchain/go/bin:$PATH"
fi
info="$source/Resources/Info.plist"
version="$(plutil -extract CFBundleShortVersionString raw "$info")"
name="$(plutil -extract CFBundleName raw "$info")"
stem="BOES-WhatsApp-Pager-$version"
"$source/Scripts/build-app.sh" "$stage/product"
ditto -c -k --sequesterRsrc --keepParent "$stage/product/$name.app" "$stage/$stem-macOS-$(uname -m).zip"

# Include the corresponding project and dependency sources alongside the binary.
(cd "$source/Helper" && go mod vendor)
mkdir -p "$stage/archive"
git -C "$project" archive HEAD | tar -xf - -C "$stage/archive"
mv "$source/Helper/vendor" "$stage/archive/Helper/vendor"
mv "$stage/archive" "$stage/$stem-source"
COPYFILE_DISABLE=1 tar -czf "$stage/$stem-source.tar.gz" -C "$stage" "$stem-source"

for file in "$stage/$stem-macOS-$(uname -m).zip" "$stage/$stem-source.tar.gz"; do
    mv -f "$file" "$project/dist/"
    printf '%s\n' "$project/dist/$(basename "$file")"
done
