#!/bin/sh
set -eu
cd "$(dirname "$0")"
"${ZIG:-zig}" cc -target x86_64-windows-gnu -std=c17 -Wall -Wextra -Oz -s bridge.c -o Bridge.exe -lwinhttp -lcrypt32 -lbcrypt -ladvapi32
