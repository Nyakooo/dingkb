#!/usr/bin/env sh
set -eu

REPO="Nyakooo/dingkb"
INSTALL_DIR="${DINGKB_INSTALL_DIR:-$HOME/.local/bin}"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$OS" in
  linux) OS="linux" ;;
  darwin) OS="darwin" ;;
  *)
    echo "不支持的操作系统: $OS" >&2
    exit 1
    ;;
esac

ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *)
    echo "不支持的架构: $ARCH" >&2
    exit 1
    ;;
esac

ASSET="dingkb-${OS}-${ARCH}.tar.gz"
BASE_URL="https://github.com/${REPO}/releases/latest/download"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

echo "正在下载 ${ASSET}..."
curl -fL --progress-bar "${BASE_URL}/${ASSET}" -o "${TMP_DIR}/${ASSET}"

if curl -fsSL "${BASE_URL}/checksums.txt" -o "${TMP_DIR}/checksums.txt" 2>/dev/null; then
  EXPECTED="$(awk -v f="$ASSET" '$2 == f || $2 == "*"f {print $1}' "${TMP_DIR}/checksums.txt" | head -n 1)"
  if [ -n "$EXPECTED" ]; then
    if command -v sha256sum >/dev/null 2>&1; then
      ACTUAL="$(sha256sum "${TMP_DIR}/${ASSET}" | awk '{print $1}')"
    elif command -v shasum >/dev/null 2>&1; then
      ACTUAL="$(shasum -a 256 "${TMP_DIR}/${ASSET}" | awk '{print $1}')"
    else
      ACTUAL=""
    fi
    if [ -n "$ACTUAL" ] && [ "$ACTUAL" != "$EXPECTED" ]; then
      echo "SHA-256 校验失败: 预期 ${EXPECTED}，实际 ${ACTUAL}" >&2
      exit 1
    fi
  fi
fi

mkdir -p "$INSTALL_DIR"
tar -xzf "${TMP_DIR}/${ASSET}" -C "$TMP_DIR"
install -m 755 "${TMP_DIR}/dingkb" "${INSTALL_DIR}/dingkb"

echo "✓ DingKB 已安装到 ${INSTALL_DIR}/dingkb"
case ":$PATH:" in
  *":${INSTALL_DIR}:"*) ;;
  *)
    echo "提示：请将 ${INSTALL_DIR} 加入 PATH，例如："
    echo "  export PATH=\"${INSTALL_DIR}:\$PATH\""
    ;;
esac
echo "运行 dingkb 打开终端界面，或运行 dingkb --version 查看版本。"
