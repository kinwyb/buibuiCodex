#!/bin/zsh
cd "$(dirname "$0")"

case "${1:-macos}" in
  macos|darwin)
    go tool mygo build -platform darwin/arm64 -skip-dmg .
    ;;
  windows)
    go tool mygo build -platform windows/amd64 .
    ;;
  *)
    echo "用法: $0 [macos|windows]" >&2
    exit 1
    ;;
esac
