#!/bin/zsh
cd "$(dirname "$0")"
go tool mygo build -platform darwin/arm64 -skip-dmg .
