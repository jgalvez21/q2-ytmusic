#!/bin/sh
# q2-ytmusic for the Shanling Q2: static Go for 32-bit little-endian MIPS with soft float, staged with
# its card files in OUT/.subsonic and zipped as a release ships it, OUT/q2-ytmusic-vX.Y-SHA.zip, to unzip
# at the card's root (or for System settings -> App Store to install).
#   contrib/shanlingq2/build.sh [OUT]
# Needs Go 1.22 or later, python3, git and Zig (pip install ziglang==0.17.1) for QuickJS, the
# Premium audio solver's engine (contrib/qjs/build-qjs.sh).
set -eu
APP=ytmusic
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
OUT=${1:-$ROOT/target/shanlingq2}
mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)
VERSION=$(sed -n 's/^const version = "q2-\(v[0-9.]*\)"$/\1/p' "$ROOT/cmd/q2-$APP/main.go")
[ -n "$VERSION" ] || { echo "build.sh: no version constant in cmd/q2-$APP/main.go" >&2; exit 1; }
SHA=$(git -C "$ROOT" rev-parse --short=7 HEAD 2>/dev/null || echo local)

R="$OUT/.$APP"
rm -rf "$R"
mkdir -p "$R"
cd "$ROOT"
CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat \
    go build -trimpath -ldflags='-s -w -buildid=' -o "$R/q2-$APP" "./cmd/q2-$APP"
sh "$ROOT/contrib/qjs/build-qjs.sh" mipsel "$R/qjs"
cp "$ROOT/solver/serve.js" "$R/serve.js"
{ cat "$ROOT/NOTICE"; printf '\n\nqjs is QuickJS-ng v0.18.0 (https://github.com/quickjs-ng/quickjs):\n\n'
  cat "$ROOT/contrib/qjs/LICENSE.quickjs-ng"; } > "$R/LICENSES.txt"
cp "$HERE/launcher.sh" "$R/run"
cp "$HERE/q2app" "$HERE/icon.png" "$HERE/icon-40.png" "$HERE"/bar-*.png "$R/"
chmod 755 "$R/q2-$APP" "$R/run" "$R/qjs"
chmod 644 "$R/serve.js" "$R/LICENSES.txt"
chmod 644 "$R/q2app" "$R/icon.png" "$R/icon-40.png" "$R"/bar-*.png
rm -f "$OUT"/q2-$APP-*.zip
python3 -I "$HERE/package.py" "$R" "$OUT/q2-$APP-$VERSION-$SHA.zip"
