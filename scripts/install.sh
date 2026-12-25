#!/usr/bin/env sh
# Instalador do orq via GitHub Releases (linux/amd64 e linux/arm64), sem exigir Go nem plugin TUI.
# Uso:
#   sh scripts/install.sh [--version vX.Y.Z] [--dest ~/.local/bin/orq]
set -eu

REPO="${ORQ_RELEASE_REPO:-BasisTI/orq}"
VERSION="${ORQ_VERSION:-latest}"
DEST="${ORQ_INSTALL_DEST:-$HOME/.local/bin/orq}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --version) VERSION="$2"; shift 2 ;;
    --dest) DEST="$2"; shift 2 ;;
    *) echo "opção desconhecida: $1" >&2; exit 2 ;;
  esac
done

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$OS" in
  linux) ;;
  *) echo "sistema não suportado nesta release: $OS (suportado: linux)" >&2; exit 1 ;;
esac
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "arquitetura não suportada: $ARCH (suportadas: amd64, arm64)" >&2; exit 1 ;;
esac

if [ "$VERSION" = "latest" ]; then
  VERSION="$(curl -fsSL "https://api.github.com/repos/${REPO}/releases/latest" | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)"
  if [ -z "$VERSION" ]; then
    echo "não foi possível descobrir a última release em ${REPO}" >&2
    exit 1
  fi
fi

ASSET="orq_${VERSION}_${OS}_${ARCH}"
BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

curl -fsSL "${BASE_URL}/${ASSET}" -o "${TMP}/${ASSET}"
curl -fsSL "${BASE_URL}/SHA256SUMS" -o "${TMP}/SHA256SUMS"

EXPECTED="$(awk -v f="$ASSET" '$2 == f {print $1}' "${TMP}/SHA256SUMS")"
if [ -z "$EXPECTED" ]; then
  echo "checksum de ${ASSET} não encontrado em SHA256SUMS" >&2
  exit 1
fi
ACTUAL="$(sha256sum "${TMP}/${ASSET}" | awk '{print $1}')"
if [ "$EXPECTED" != "$ACTUAL" ]; then
  echo "checksum divergente para ${ASSET}: esperado ${EXPECTED}, obtido ${ACTUAL}" >&2
  exit 1
fi

mkdir -p "$(dirname "$DEST")"
chmod 0755 "${TMP}/${ASSET}"
cp "${TMP}/${ASSET}" "${DEST}.new"
chmod 0755 "${DEST}.new"
HAD_PREV=0
if [ -f "$DEST" ]; then
  cp "$DEST" "${DEST}.prev"
  HAD_PREV=1
fi
mv -f "${DEST}.new" "$DEST"

if ! "$DEST" version >/dev/null 2>&1; then
  echo "falha na prova de execução de ${DEST}; restaurando binário anterior" >&2
  if [ "$HAD_PREV" = "1" ]; then
    mv -f "${DEST}.prev" "$DEST"
  else
    rm -f "$DEST"
  fi
  exit 1
fi
rm -f "${DEST}.prev"

CFG_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/orq"
mkdir -p "$CFG_DIR"
if [ ! -f "${CFG_DIR}/orq.env" ]; then
  umask 077
  printf '# Configuração do orq (permissão 0600)\n# ORQ_SERVIDOR_URL=https://...\n# ORQ_RUNTIME=herdr-core\n' > "${CFG_DIR}/orq.env"
  chmod 0600 "${CFG_DIR}/orq.env"
fi

echo "orq ${VERSION} (${OS}/${ARCH}) instalado em ${DEST}"
"$DEST" version
