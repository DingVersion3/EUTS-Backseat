#!/bin/sh
# Builds everything into dist/. Needs Go and zig (pip install ziglang).
set -e
cd "$(dirname "$0")"
mkdir -p dist
M=plugin/minhook
for f in hook buffer trampoline hde/hde64; do
	python3 -m ziglang cc -target x86_64-windows-gnu -O2 -c -I$M/include $M/src/$f.c -o dist/$(basename $f).o
done
python3 -m ziglang c++ -target x86_64-windows-gnu -shared -O2 -s -Iplugin/sdk -I$M/include plugin/plugin.cpp plugin/npc.cpp plugin/scream.cpp dist/*.o plugin/plugin.def -lws2_32 -luser32 -luuid -o dist/backseat.dll
rm -f dist/*.pdb dist/*.lib dist/*.o
mv dist/backseat.dll app/plugin.bin   # goes inside the exe, the installer unpacks it
cd app
go vet ./... && go test ./...
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H windowsgui" -o ../dist/backseat.exe .
