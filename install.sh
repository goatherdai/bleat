#!/bin/sh
# install.sh — download and install the latest bleat release binary.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/goatherdai/bleat/main/install.sh | sh
#
# Honours NO_COLOR. Installs to /usr/local/bin when writable, else
# $HOME/.local/bin. Set BLEAT_INSTALL_DIR to override.
#
# The release asset names used here (bleat-<os>-<arch>) come from the matrix in
# .github/workflows/release-please.yml — that workflow is the source of truth.
set -eu

REPO="goatherdai/bleat"
BIN_NAME="bleat"

# --- small logging helpers ----------------------------------------------
# Portable colour: build the escape from printf, never bash-only $'\033'.
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
  ESC=$(printf '\033')
  _r="${ESC}[0m"; _blue="${ESC}[1;34m"; _yellow="${ESC}[1;33m"; _red="${ESC}[1;31m"
else
  _r=''; _blue=''; _yellow=''; _red=''
fi
info() { printf '%s==>%s %s\n' "$_blue" "$_r" "$*"; }
warn() { printf '%swarning:%s %s\n' "$_yellow" "$_r" "$*" >&2; }
err()  { printf '%serror:%s %s\n' "$_red" "$_r" "$*" >&2; }

die() { err "$*"; exit 1; }

# --- prerequisites ------------------------------------------------------
command -v curl >/dev/null 2>&1 || die "curl is required to download bleat but was not found on PATH"
command -v uname >/dev/null 2>&1 || die "uname is required to detect your platform but was not found on PATH"

# --- platform detection -------------------------------------------------
uname_s="$(uname -s)"
uname_m="$(uname -m)"

case "$uname_s" in
  Linux)  GOOS="linux"  ;;
  Darwin) GOOS="darwin" ;;
  *)
    err "unsupported operating system: $uname_s"
    err "bleat ships prebuilt binaries for Linux and macOS; on Windows use install.ps1."
    exit 1
    ;;
esac

case "$uname_m" in
  x86_64|amd64)  GOARCH="amd64" ;;
  arm64|aarch64) GOARCH="arm64" ;;
  *)
    err "unsupported architecture: $uname_m"
    err "bleat ships prebuilt binaries for amd64 and arm64 only."
    exit 1
    ;;
esac

# Asset name matches the release matrix in .github/workflows/release-please.yml.
ASSET="${BIN_NAME}-${GOOS}-${GOARCH}"

# --- pick an install directory -----------------------------------------
if [ -n "${BLEAT_INSTALL_DIR:-}" ]; then
  INSTALL_DIR="$BLEAT_INSTALL_DIR"
elif [ -w /usr/local/bin ] 2>/dev/null; then
  INSTALL_DIR="/usr/local/bin"
else
  INSTALL_DIR="${HOME}/.local/bin"
fi

info "Installing to ${INSTALL_DIR}"
mkdir -p "$INSTALL_DIR" || die "could not create ${INSTALL_DIR}"

# --- download -----------------------------------------------------------
DOWNLOAD_URL="https://github.com/${REPO}/releases/latest/download/${ASSET}"
# Stage inside INSTALL_DIR so the promote below is a same-filesystem rename
# (atomic, and never a cross-device copy that can leave a half-written binary).
TMP_DIR="$(mktemp -d "${INSTALL_DIR}/.bleat-install.XXXXXX")"
# Clean up the temp dir on normal exit; on interrupt, stop immediately (the
# EXIT trap then runs the cleanup) instead of resuming into the failure branch.
cleanup() { rm -rf "$TMP_DIR"; }
trap cleanup EXIT
trap 'exit 130' INT TERM

info "Downloading ${ASSET}"
if ! curl -fsSL "$DOWNLOAD_URL" -o "${TMP_DIR}/${ASSET}"; then
  err "failed to download ${DOWNLOAD_URL}"
  err "There may be no release published yet, or the asset is missing from the latest release."
  err "You can build from source instead:  go install github.com/${REPO}/cmd/${BIN_NAME}@latest"
  exit 1
fi

# --- install ------------------------------------------------------------
TARGET="${INSTALL_DIR}/${BIN_NAME}"
# Replacing a running binary in place can fail with 'text file busy' on Linux;
# rename the current one aside first. The staged download is already inside
# INSTALL_DIR, so the promote is a same-filesystem rename. The .old backup is
# removed only AFTER a successful promote, so a failed upgrade leaves the
# previous binary recoverable as TARGET.old.
if [ -e "$TARGET" ]; then
  mv -f "$TARGET" "${TARGET}.old" 2>/dev/null || true
fi
if ! mv -f "${TMP_DIR}/${ASSET}" "$TARGET"; then
  # Restore the previous binary so a failed promote is not a broken install.
  if [ -e "${TARGET}.old" ] && [ ! -e "$TARGET" ]; then
    mv -f "${TARGET}.old" "$TARGET" 2>/dev/null || true
  fi
  die "could not promote ${TMP_DIR}/${ASSET} to ${TARGET}"
fi
chmod 0755 "$TARGET" || die "could not make ${TARGET} executable"
rm -f "${TARGET}.old"

info "Installed bleat ${GOOS}/${GOARCH} to ${TARGET}"

# --- PATH hint ----------------------------------------------------------
case ":${PATH}:" in
  *":${INSTALL_DIR}:"*) ;;
  *)
    warn "${INSTALL_DIR} is not on your PATH. Add it with:"
    warn "  echo 'export PATH=\"${INSTALL_DIR}:\$PATH\"' >> ~/.profile"
    ;;
esac

# --- report installed version ------------------------------------------
if "$TARGET" version >/dev/null 2>&1; then
  printf '    %s\n' "$("$TARGET" version)"
fi
info "Done. Run '${BIN_NAME} prime' to get started."
