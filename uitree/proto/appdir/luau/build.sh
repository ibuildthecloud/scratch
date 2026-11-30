#!/bin/sh
# build.sh: build the Luau host (host/*.cpp) and statefs.
#
#	build/luauhost	a static Linux binary (musl), run in h9 from #L
#	build/statefs	the client state server, run on the host
#
# Luau is fetched into third_party/luau (0.748) the first time. The host is
# C++, compiled with zig c++ for x86_64-linux-musl, so it needs nothing
# from the Alpine root. $ZIG names zig (0.16).
set -eu
here=$(cd "$(dirname "$0")" && pwd)
cd "$here"
ZIG=${ZIG:-$(ls -d "$HOME"/.local/share/mise/installs/zig/0.16.0 2>/dev/null)/zig}
[ -x "$ZIG" ] || ZIG=zig
L=third_party/luau
if [ ! -d $L ]; then
	mkdir -p third_party
	git clone -q --depth 1 --branch 0.748 https://github.com/luau-lang/luau $L
fi
mkdir -p build/obj
CXX="$ZIG c++ -target x86_64-linux-musl -std=c++17 -O2"
INC="-I$L/VM/include -I$L/VM/src -I$L/Compiler/include -I$L/Ast/include -I$L/Bytecode/include -I$L/Common/include -I$L/Analysis/include -I$L/Config/include"

# Luau's libraries, once: object files are kept.
jobs=""
# The type checker (Analysis, Config) too: types are enforced (host/check.cpp).
for f in $L/Common/src/*.cpp $L/Ast/src/*.cpp $L/Bytecode/src/*.cpp $L/Compiler/src/*.cpp $L/VM/src/*.cpp $L/Analysis/src/*.cpp $L/Config/src/*.cpp; do
	o=build/obj/$(basename "$(dirname "$(dirname "$f")")")_$(basename "$f" .cpp).o
	[ -f "$o" ] || jobs="$jobs $f:$o"
done
if [ -n "$jobs" ]; then
	echo "luau: compiling $(echo $jobs | wc -w) files" >&2
	echo $jobs | tr ' ' '\n' | xargs -P 16 -I{} sh -c 'f=${1%%:*}; o=${1#*:}; '"$CXX $INC"' -c "$f" -o "$o"' _ {}
fi
$CXX $INC -Ihost host/*.cpp build/obj/*.o -static -pthread -o build/luauhost
echo build/luauhost

# The runtime itself type-checks (strict), or the build fails.
(cd runtime && ../build/luauhost --check . host.d.luau init.luau) || { echo "runtime: type errors" >&2; exit 1; }
echo "runtime: types check" >&2

# The Linux root luauhost runs in (#L): empty but for where h9 puts
# Plan 9's namespace (/9) and the usual mount points.
mkdir -p build/root/9 build/root/dev build/root/tmp build/root/proc

# statefs (Go).
if ls statefs/*.go >/dev/null 2>&1; then (cd statefs && go build -o ../build/statefs .); fi
echo build/statefs
