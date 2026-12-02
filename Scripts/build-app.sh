#!/bin/bash
set -euo pipefail

project="$(cd "$(dirname "$0")/.." && pwd)"
output="$project/build"
if [[ $# -gt 0 ]]; then output="$1"; fi
mkdir -p "$output"
output="$(cd "$output" && pwd)"
info="$project/Resources/Info.plist"
name="$(plutil -extract CFBundleName raw "$info")"
executable="$(plutil -extract CFBundleExecutable raw "$info")"
identifier="$(plutil -extract CFBundleIdentifier raw "$info")"
minimum="$(plutil -extract LSMinimumSystemVersion raw "$info")"
target="$output/$name.app"
if [[ -e "$target" ]] && [[ "$(plutil -extract CFBundleIdentifier raw "$target/Contents/Info.plist")" != "$identifier" ]]; then
    echo "Another app already occupies the destination." >&2
    exit 1
fi

go="$(command -v go || true)"
if [[ -z "$go" ]]; then go="$project/.build/toolchain/go/bin/go"; fi
if [[ ! -x "$go" ]]; then
    echo "Building the WhatsApp component requires Go 1.26 or later." >&2
    exit 1
fi
stage="$(mktemp -d "$output/.boes-pager.XXXXXX")"
trap 'rm -rf "$stage"' EXIT
app="$stage/$name.app"
contents="$app/Contents"
mkdir -p "$contents/MacOS" "$contents/Resources"

cd "$project"
swift build -c release --product "$executable"
bin="$(swift build -c release --show-bin-path)"
install -m 755 "$bin/$executable" "$contents/MacOS/$executable"
install -m 644 Resources/Info.plist "$contents/Info.plist"
xcrun xcstringstool compile "$project/Resources/Localizable.xcstrings" --output-directory "$contents/Resources"
xcrun actool "$project/Artwork/AppIcon.icon" "$project/Artwork/Assets.xcassets" --compile "$contents/Resources" \
    --platform macosx --target-device mac --minimum-deployment-target "$minimum" --app-icon AppIcon \
    --output-partial-info-plist "$stage/icon.plist"
(cd "$stage" && /usr/libexec/PlistBuddy -c "Merge icon.plist" "$contents/Info.plist")
plutil -replace CFBundleIconName -string AppIcon "$contents/Info.plist"

cd Helper
sdk="$(xcrun --sdk macosx --show-sdk-path)"
export MACOSX_DEPLOYMENT_TARGET=13.0
export CGO_CFLAGS="-I$sdk/usr/include"
export CGO_LDFLAGS="-L$sdk/usr/lib"
module_mode=readonly
if [[ -f vendor/modules.txt ]]; then module_mode=vendor; fi
"$go" build -mod="$module_mode" -tags 'libsqlite3 sqlite_omit_load_extension' -trimpath -o "$contents/MacOS/whatsapp-helper" .
notices="$contents/Resources/Third-Party-Notices.txt"
printf 'Go standard library\n\n' > "$notices"
cat "$("$go" env GOROOT)/LICENSE" >> "$notices"
"$go" list -mod="$module_mode" -deps -tags 'libsqlite3 sqlite_omit_load_extension' \
    -f '{{with .Module}}{{if not .Main}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}' . | sort -u | \
while IFS='|' read -r module version directory; do
    [[ -n "$module" ]] || continue
    if [[ "$module_mode" == vendor ]]; then directory="vendor/$module"; fi
    printf '\n----------\n%s %s\n' "$module" "$version" >> "$notices"
    for file in "$directory"/LICENSE* "$directory"/NOTICE* "$directory"/COPYING* "$directory"/CREDITS*; do
        if [[ -f "$file" ]]; then cat "$file" >> "$notices"; fi
    done
done
xattr -cr "$app"
identity="${BOES_CODE_SIGN_IDENTITY:--}"
codesign --force --sign "$identity" "$contents/MacOS/whatsapp-helper"
codesign --force --sign "$identity" "$app"
codesign --verify --deep --strict "$app"

# Publish on the same volume so a failed rebuild leaves the previous app usable.
swift - "$app" "$target" <<'SWIFT'
import Darwin
import Foundation

let source = CommandLine.arguments[1], destination = CommandLine.arguments[2]
if renamex_np(source, destination, UInt32(RENAME_EXCL)) != 0 {
    guard errno == EEXIST, renamex_np(source, destination, UInt32(RENAME_SWAP)) == 0 else {
        perror("publish")
        exit(1)
    }
}
SWIFT
codesign --verify --deep --strict "$target"
echo "$target"
