#!/bin/sh
# QuickJS-ng for q2-ytmusic's Premium audio, built with Zig from the pinned release:
#   contrib/qjs/build-qjs.sh mipsel OUT   the Q2's qjs: static MIPS32r2, soft float (package.py marks nan2008)
#   contrib/qjs/build-qjs.sh wasm OUT     WebAssembly (WASI) for Q2 Sync, which compiles players to its bytecode
#   contrib/qjs/build-qjs.sh host OUT     this machine's, for the tests (Q2YTM_SOLVER)
# The Q2 and Q2 Sync must run the same QuickJS: bytecode is only read by the version that wrote it.
# Needs git and Zig (pip install ziglang==0.17.1; then "python3 -m ziglang" is zig).
set -eu
TAG=v0.18.0
COMMIT=d7215b0ad3fc2c562e8317fd9bca058fd4863804
TARGET=$1 OUT=$2
SRC=${QJS_SRC:-${XDG_CACHE_HOME:-$HOME/.cache}/q2-ytmusic/quickjs-$TAG}
if [ ! -f "$SRC/quickjs.c" ]; then
    rm -rf "$SRC"
    git clone -q --depth 1 --branch "$TAG" https://github.com/quickjs-ng/quickjs.git "$SRC"
fi
[ "$(git -C "$SRC" rev-parse HEAD)" = "$COMMIT" ] || { echo "build-qjs.sh: $SRC is not $TAG ($COMMIT)" >&2; exit 1; }
ZIG=${ZIG:-}
if [ -z "$ZIG" ]; then
    if command -v zig >/dev/null; then ZIG=zig; else ZIG="python3 -m ziglang"; fi
fi
FILES="gen/repl.c gen/standalone.c qjs.c dtoa.c libregexp.c libunicode.c quickjs.c quickjs-libc.c"
DEFS="-O2 -D_GNU_SOURCE -DQJS_BUILD_LIBC -w"
cd "$SRC"
case $TARGET in
mipsel) $ZIG cc -target mipsel-linux-musleabi -mcpu=mips32r2 -static -s $DEFS $FILES -lm -o "$OUT" ;;
wasm)   $ZIG cc -target wasm32-wasi -s $DEFS -D_WASI_EMULATED_PROCESS_CLOCKS -D_WASI_EMULATED_SIGNAL $FILES -lm \
            -lwasi-emulated-process-clocks -lwasi-emulated-signal -Wl,-z,stack-size=8388608 -o "$OUT" ;;
host)   $ZIG cc $DEFS $FILES -lm -o "$OUT" ;;
*) echo "build-qjs.sh: target mipsel, wasm or host" >&2; exit 2 ;;
esac
