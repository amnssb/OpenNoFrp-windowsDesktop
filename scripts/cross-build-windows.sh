#!/usr/bin/env bash
# OpenNoFrp Desktop - Linux/macOS Pure-Go Cross-Compilation Script for Windows
#
# Builds frontend/dist, compiles pure-Go (CGO_ENABLED=0) Wails v2 Windows binaries
# for windows/amd64 and windows/arm64, packages portable .zip bundles including
# WINTUN-LICENSE.txt, and writes dist/SHA256SUMS.txt.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

VERSION="${VERSION:-}"
COMMIT="${COMMIT:-}"
BUILD_DATE="${BUILD_DATE:-$(date -u +"%Y-%m-%dT%H:%M:%SZ")}"
ARCHS="${ARCHS:-amd64 arm64}"
OUT_DIR="${OUT_DIR:-${REPO_ROOT}/dist}"
SKIP_FRONTEND="${SKIP_FRONTEND:-0}"
SKIP_WINRES="${SKIP_WINRES:-0}"

usage() {
  cat <<'EOF'
Usage: scripts/cross-build-windows.sh [options]

Options:
  --version <ver>     Release version (default: read from wails.json or 0.1.1)
  --archs "<list>"    Space-separated Windows GOARCH list (default: "amd64 arm64")
  --out-dir <dir>     Output directory (default: ./dist)
  --skip-frontend     Skip building frontend/dist
  --skip-winres       Skip generating Windows PE resources (.syso)
  -h, --help          Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version)
      VERSION="$2"
      shift 2
      ;;
    --archs)
      ARCHS="$2"
      shift 2
      ;;
    --out-dir)
      OUT_DIR="$2"
      shift 2
      ;;
    --skip-frontend)
      SKIP_FRONTEND=1
      shift
      ;;
    --skip-winres)
      SKIP_WINRES=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

log() {
  printf '[cross-build-windows] %s\n' "$*"
}

resolve_version() {
  local raw="$1"
  if [[ -z "$raw" && -f "${REPO_ROOT}/wails.json" ]]; then
    raw="$(python3 -c 'import json,sys; d=json.load(open(sys.argv[1], encoding="utf-8")); print(d.get("info",{}).get("productVersion",""))' "${REPO_ROOT}/wails.json" 2>/dev/null || true)"
  fi
  if [[ -z "$raw" ]]; then
    raw="0.1.1"
  fi
  raw="${raw#v}"
  raw="${raw#V}"
  printf '%s' "$raw"
}

resolve_commit() {
  local raw="$1"
  if [[ -z "$raw" ]]; then
    raw="$(git -C "${REPO_ROOT}" rev-parse --short HEAD 2>/dev/null || printf 'dev')"
  fi
  printf '%s' "$raw"
}

create_zip() {
  local stage_dir="$1"
  local zip_path="$2"
  rm -f "${zip_path}"
  if command -v zip >/dev/null 2>&1; then
    (cd "${stage_dir}" && zip -q -r "${zip_path}" .)
  else
    python3 - "${stage_dir}" "${zip_path}" <<'PY'
import os, sys, zipfile
src, dst = sys.argv[1], sys.argv[2]
with zipfile.ZipFile(dst, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=9) as zf:
    for root, _, files in os.walk(src):
        for fn in sorted(files):
            full = os.path.join(root, fn)
            rel = os.path.relpath(full, src)
            zf.write(full, rel)
PY
  fi
}

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "$1"
  fi
}

resolve_four_part_version() {
  local numeric="${1%%[-+]*}"
  local IFS='.'
  read -r -a parts <<< "${numeric}"
  local p0="${parts[0]:-0}"
  local p1="${parts[1]:-0}"
  local p2="${parts[2]:-0}"
  local p3="${parts[3]:-0}"
  printf '%s.%s.%s.%s' "$p0" "$p1" "$p2" "$p3"
}

cleanup() {
  rm -f "${REPO_ROOT}"/cmd/opennofrp-desktop/rsrc_*.syso
}
trap cleanup EXIT

CLEAN_VERSION="$(resolve_version "${VERSION}")"
VERSION_TAG="v${CLEAN_VERSION}"
VERSION_4="$(resolve_four_part_version "${CLEAN_VERSION}")"
COMMIT="$(resolve_commit "${COMMIT}")"
WINTUN_LICENSE="${REPO_ROOT}/internal/core/wintunutil/assets/WINTUN-LICENSE.txt"

if [[ ! -f "${WINTUN_LICENSE}" ]]; then
  echo "ERROR: Missing required Wintun license file: ${WINTUN_LICENSE}" >&2
  exit 1
fi

mkdir -p "${OUT_DIR}"
OUT_DIR="$(cd "${OUT_DIR}" && pwd)"

log "Building OpenNoFrp Desktop ${VERSION_TAG} (commit=${COMMIT}, date=${BUILD_DATE}, archs=${ARCHS})"

# 1. Build frontend assets
if [[ "${SKIP_FRONTEND}" != "1" ]]; then
  if [[ -f "${REPO_ROOT}/frontend/package.json" ]]; then
    log "Building frontend/dist..."
    (
      cd "${REPO_ROOT}/frontend"
      if [[ ! -d node_modules ]]; then
        if [[ -f package-lock.json ]]; then
          npm ci
        else
          npm install
        fi
      fi
      npm run build
    )
  else
    log "frontend/package.json not found; keeping existing frontend/dist assets."
  fi
fi

LDFLAGS="-H=windowsgui -s -w"
LDFLAGS+=" -X opennofrp-windowsdesktop/internal/core/version.Version=${VERSION_TAG}"
LDFLAGS+=" -X opennofrp-windowsdesktop/internal/core/version.Commit=${COMMIT}"
LDFLAGS+=" -X opennofrp-windowsdesktop/internal/core/version.BuildDate=${BUILD_DATE}"

ARTIFACTS=()

# 2. Generate Windows PE resources (.syso)
if [[ "${SKIP_WINRES}" != "1" ]]; then
  log "Generating Windows PE resources (.syso) via go-winres..."
  (
    cd "${REPO_ROOT}"
    if command -v go-winres >/dev/null 2>&1; then
      go-winres make \
        --in build/windows/winres/winres.json \
        --out cmd/opennofrp-desktop/rsrc \
        --arch amd64,arm64 \
        --product-version "${CLEAN_VERSION}" \
        --file-version "${VERSION_4}"
    else
      go run github.com/tc-hib/go-winres@v0.3.3 make \
        --in build/windows/winres/winres.json \
        --out cmd/opennofrp-desktop/rsrc \
        --arch amd64,arm64 \
        --product-version "${CLEAN_VERSION}" \
        --file-version "${VERSION_4}"
    fi
  )
fi

# 3. Cross-compile pure-Go Windows executables and package portable zips
for arch in ${ARCHS}; do
  bin_name="opennofrp-desktop-windows-${arch}.exe"
  bin_path="${OUT_DIR}/${bin_name}"

  log "Compiling ${bin_name} (CGO_ENABLED=0 GOOS=windows GOARCH=${arch})..."
  (
    cd "${REPO_ROOT}"
    CGO_ENABLED=0 GOOS=windows GOARCH="${arch}" \
      go build -trimpath -tags "desktop,production" -ldflags "${LDFLAGS}" \
      -o "${bin_path}" ./cmd/opennofrp-desktop
  )
  ARTIFACTS+=("${bin_name}")

  zip_name="OpenNoFrp-windowsDesktop-${CLEAN_VERSION}-windows-${arch}-portable.zip"
  zip_path="${OUT_DIR}/${zip_name}"
  stage_dir="$(mktemp -d)"

  cp "${bin_path}" "${stage_dir}/opennofrp-desktop.exe"
  cp "${WINTUN_LICENSE}" "${stage_dir}/WINTUN-LICENSE.txt"
  : > "${stage_dir}/portable.flag"
  cat > "${stage_dir}/PORTABLE-README.txt" <<EOF
OpenNoFrp Desktop ${VERSION_TAG} (windows/${arch} Portable)
============================================================

True Portable Mode (Zero C: Writes):
- This archive includes an empty \`portable.flag\` file beside opennofrp-desktop.exe.
- When \`portable.flag\` is present, all configs, profiles, credentials, state, and
  logs are stored in a local \`data\\\` folder next to opennofrp-desktop.exe, with
  zero writes to the C: drive (%AppData% / %ProgramData%).

Quick Start:
1. Extract this archive to any folder (e.g. D:\Apps\OpenNoFrp) and run
   opennofrp-desktop.exe directly (runs as standard user).
2. For transparent source-IP preservation (Wintun + gVisor) and background
   Windows SCM daemon mode, install the service from the in-app Services view
   or run in an Administrator PowerShell:

     .\opennofrp-desktop.exe service install -name OpenNoFrpClient
     .\opennofrp-desktop.exe service start -name OpenNoFrpClient

3. Custom data directory (non-C drive supported):

     .\opennofrp-desktop.exe service install -name OpenNoFrpClient -c "D:\OpenNoFrp\client.toml" -state-dir "D:\OpenNoFrp"

Third-Party Notice:
This package embeds WireGuard LLC's Wintun driver binaries. See WINTUN-LICENSE.txt.
EOF

  log "Packaging ${zip_name}..."
  create_zip "${stage_dir}" "${zip_path}"
  rm -rf "${stage_dir}"
  ARTIFACTS+=("${zip_name}")
done

# 3. Generate SHA256SUMS.txt
CHECKSUMS_FILE="${OUT_DIR}/SHA256SUMS.txt"
: > "${CHECKSUMS_FILE}"
while IFS= read -r artifact; do
  [[ -z "${artifact}" ]] && continue
  hash="$(sha256_file "${OUT_DIR}/${artifact}")"
  printf '%s  %s\n' "${hash}" "${artifact}" >> "${CHECKSUMS_FILE}"
done < <(printf '%s\n' "${ARTIFACTS[@]}" | LC_ALL=C sort)

log "Generated ${CHECKSUMS_FILE}:"
cat "${CHECKSUMS_FILE}"
log "Done. Artifacts written to ${OUT_DIR}"
