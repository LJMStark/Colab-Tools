#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT_DIR"

VERSION="$(python3 -c 'import json; print(json.load(open("mygo.json"))["version"])')"
HOST_ARCH="$(uname -m)"
MAC_ARCH="$HOST_ARCH"
MAKE_ZIP=false
DO_INSTALL=false

for arg in "$@"; do
  case "$arg" in
    --mac) ;;
    --arch=*) MAC_ARCH="${arg#--arch=}" ;;
    --zip) MAKE_ZIP=true ;;
    --install) DO_INSTALL=true ;;
    *)
      echo "Unknown flag: $arg" >&2
      echo "Usage: $0 [--mac] [--arch=arm64|x86_64] [--zip] [--install]" >&2
      exit 2
      ;;
  esac
done

case "$MAC_ARCH" in
  arm64) GO_ARCH=arm64 ;;
  x86_64) GO_ARCH=amd64 ;;
  *) echo "Unsupported Mac architecture: $MAC_ARCH (expected arm64 or x86_64)" >&2; exit 2 ;;
esac
if [[ "$(uname -s)" != Darwin ]]; then
  echo "Packaging and signing the Mac app requires macOS" >&2
  exit 2
fi
if $DO_INSTALL && [[ "$MAC_ARCH" != "$HOST_ARCH" ]]; then
  echo "--install requires the native $HOST_ARCH build on this Mac" >&2
  exit 2
fi

export GOTOOLCHAIN=auto
export CGO_ENABLED=0
export GOFLAGS="-trimpath"

mkdir -p build

audit_no_local_paths() {
  local bin="$1"
  local matches
  matches="$(strings "$bin" | grep -E '/Users/[A-Za-z0-9._-]+/' || true)"
  if [[ -n "$matches" ]]; then
    echo "ERROR: local user path leaked into binary: $bin" >&2
    printf '%s\n' "$matches" | head -n 10 >&2
    exit 1
  fi
}

echo "== Building macOS $MAC_ARCH (.app) v${VERSION} =="
go tool mygo build -platform "darwin/$GO_ARCH" -skip-dmg -o build/mac .

MAC_APP="build/mac/darwin-$GO_ARCH/Colab Tools.app"
MAC_BIN="$MAC_APP/Contents/MacOS/Colab Tools"
ACTUAL_ARCH="$(lipo -archs "$MAC_BIN")"
if [[ "$ACTUAL_ARCH" != "$MAC_ARCH" ]]; then
  echo "ERROR: expected $MAC_ARCH executable, found $ACTUAL_ARCH" >&2
  exit 1
fi

audit_no_local_paths "$MAC_BIN"
codesign --verify --deep --strict "$MAC_APP"
echo "Verified $MAC_ARCH bundle: $MAC_APP"

if $MAKE_ZIP; then
  MAC_ZIP="build/Colab-Tools-v${VERSION}-macOS-${MAC_ARCH}.zip"
  ZIP_STAGE="$(mktemp -d build/.zip.XXXXXX)"
  trap 'rm -rf "$ZIP_STAGE"' EXIT
  ditto -c -k --sequesterRsrc --keepParent "$MAC_APP" "$ZIP_STAGE/package.zip"
  mv -f "$ZIP_STAGE/package.zip" "$MAC_ZIP"
  echo "Packaged macOS zip: $MAC_ZIP ($(du -sh "$MAC_ZIP" | awk '{print $1}'))"
fi

if [[ "$MAC_ARCH" == "$HOST_ARCH" ]]; then
  rm -rf "build/Colab Tools.app"
  mv "$MAC_APP" "build/Colab Tools.app"
fi

if $DO_INSTALL; then
  echo "== Installing to /Applications/Colab Tools.app =="
  APP_EXEC_PATTERN="/Applications/Colab Tools.app/Contents/MacOS/"
  osascript -e 'tell application "Colab Tools" to quit' >/dev/null 2>&1 || true
  for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
    TARGET_PIDS="$(pgrep -f "$APP_EXEC_PATTERN" 2>/dev/null || true)"
    if [[ -z "$TARGET_PIDS" ]]; then
      break
    fi
    if [[ "$i" -eq 5 ]]; then
      kill -TERM $TARGET_PIDS >/dev/null 2>&1 || true
    elif [[ "$i" -eq 10 ]]; then
      kill -KILL $TARGET_PIDS >/dev/null 2>&1 || true
    fi
    sleep 0.4
  done
  REMAINING_PIDS="$(pgrep -f "$APP_EXEC_PATTERN" 2>/dev/null || true)"
  if [[ -n "$REMAINING_PIDS" ]]; then
    echo "ERROR: existing /Applications/Colab Tools.app process ($REMAINING_PIDS) did not exit; aborting install" >&2
    exit 1
  fi
  sleep 0.3
  rm -rf "/Applications/Colab Tools.app"
  ditto "build/Colab Tools.app" "/Applications/Colab Tools.app"
  xattr -dr com.apple.quarantine "/Applications/Colab Tools.app" >/dev/null 2>&1 || true
  open "/Applications/Colab Tools.app"
  echo "Launched /Applications/Colab Tools.app"
fi
