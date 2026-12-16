#!/usr/bin/env bash
# Hoist installer
#
# WARNING: This script downloads and installs hoist to your system.
# Always inspect scripts before piping curl|sh:
#   curl -fsSL https://raw.githubusercontent.com/KingPin/hoist/master/install.sh | less
#
# Env vars:
#   HOIST_VERSION         Set v2.1.0 to pin the Go release. Default: latest stable release.
#   INSTALL_DIR           Where to install the binary. Default: /usr/local/bin
#   CONFIG_DIR            Where to install config files. Default: /etc/hoist
#   HOIST_NONINTERACTIVE  Set to 1 to skip the post-install scheduling prompt.

set -euo pipefail

HOIST_REPO="KingPin/hoist"
INSTALL_DIR="${INSTALL_DIR:-/usr/local/bin}"
CONFIG_DIR="${CONFIG_DIR:-/etc/hoist}"
HOIST_VERSION="${HOIST_VERSION:-}"

err()  { echo "Error: $*" >&2; exit 1; }
warn() { echo "Warning: $*" >&2; }
info() { echo ">> $*"; }

_sha256() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{print $1}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{print $1}'
    else
        err "neither sha256sum nor shasum available"
    fi
}

# Run command with sudo iff the nearest existing ancestor of target isn't writable.
# Walking up handles deeply nested missing paths (e.g. INSTALL_DIR=$HOME/.local/bin
# when $HOME/.local doesn't exist yet — mkdir -p would succeed without sudo).
_sudo_if_needed() {
    local target="$1"; shift
    local probe="$target"
    while [[ ! -e "$probe" && "$probe" != "/" ]]; do
        probe="$(dirname "$probe")"
    done
    # Refuse to operate beneath a symlinked ancestor: a symlinked install dir
    # could silently redirect a privileged write (install/mkdir) to an
    # attacker-chosen location.
    if [[ -L "$probe" ]]; then
        err "refusing to act under symlinked path component: $probe (target: $target)"
    fi
    if [[ -w "$probe" ]]; then
        "$@" || err "step failed (target: $target): $*"
    elif command -v sudo >/dev/null 2>&1; then
        sudo "$@" || err "privileged step failed or was cancelled (target: $target): $*"
    else
        err "cannot write to $target and sudo is not available"
    fi
}

command -v curl >/dev/null 2>&1 || err "curl is required"
command -v docker >/dev/null 2>&1 || warn "docker not found — install it before running hoist"
if [[ -z $HOIST_VERSION ]]; then
    # Resolve once so the executable, config and checksums all use one stable tag.
    latest=$(curl --proto =https -fsSL --max-time 30 --connect-timeout 10 \
        -o /dev/null -w '%{url_effective}' "https://github.com/${HOIST_REPO}/releases/latest") \
        || err "cannot resolve the latest release; set HOIST_VERSION to an explicit tag"
    HOIST_VERSION=${latest##*/}
    [[ $HOIST_VERSION =~ ^v[12]\.[0-9]+\.[0-9]+$ ]] || err "expected a stable v1 or v2 release tag"
    if [[ $HOIST_VERSION == v1.* && -f $INSTALL_DIR/hoist ]]; then
        [[ $(head -c 2 "$INSTALL_DIR/hoist") == '#!' ]] || err "refusing an implicit downgrade to Bash; set HOIST_VERSION explicitly"
    fi
fi
asset=hoist.sh
case "$HOIST_VERSION" in
    v2.*)
        case "$(uname -s)" in
            Linux) os=linux ;;
            Darwin) os=darwin ;;
            *) err "unsupported operating system" ;;
        esac
        case "$(uname -m)" in
            x86_64|amd64) arch=amd64 ;;
            aarch64|arm64) arch=arm64 ;;
            *) err "unsupported architecture" ;;
        esac
        asset="hoist-${os}-${arch}" ;;
    v1.*)
        command -v jq >/dev/null 2>&1 || warn "v1 requires jq"
        if (( BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4) )); then
            warn "v1 requires Bash 4.4 or newer"
        fi ;;
    *) err "expected a v1 or v2 release tag" ;;
esac

url_prefix="https://github.com/${HOIST_REPO}/releases/download/${HOIST_VERSION}"
info "Installing hoist ${HOIST_VERSION}"

tmp=$(mktemp -d -t hoist.XXXXXX 2>/dev/null) \
    || tmp=$(mktemp -d "${TMPDIR:-/tmp}/hoist.XXXXXX") \
    || err "failed to create temp directory"
# EXIT owns cleanup; the signal traps just exit with 128+signum, which fires the
# EXIT trap exactly once. Without an explicit exit, a caught INT/TERM/HUP would
# clean up but then fall through and keep running the rest of the installer.
trap 'rm -rf "$tmp"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP

# The executable is required; hoist.conf.example is best-effort so the installer still
# works against releases that predate the conf.example asset. We use -w to
# distinguish HTTP 404 (asset genuinely missing) from network/proxy/DNS errors.
_fetch() {
    local asset="$1" optional="${2:-false}" http
    http=$(curl --proto =https -sSL --max-time 60 --connect-timeout 10 \
        -H "User-Agent: hoist-installer" \
        -w '%{http_code}' \
        -o "${tmp}/${asset}" "${url_prefix}/${asset}" 2>/dev/null) || http="000"
    case "$http" in
        200) return 0 ;;
        000) err "network failure downloading ${asset} (timeout, DNS, or connection refused)" ;;
        404)
            if [[ $optional == true ]]; then
                warn "release does not include ${asset} — skipping config seeding"
                return 1
            fi
            err "release asset ${asset} not found at ${url_prefix}/" ;;
        *) err "HTTP ${http} downloading ${asset} from ${url_prefix}/" ;;
    esac
}

have_conf=true
info "Downloading release assets from ${url_prefix}/"
_fetch "$asset"
_fetch "$asset.sha256"
_fetch hoist.conf.example         true || have_conf=false
[[ $have_conf == true ]] && { _fetch hoist.conf.example.sha256 true || have_conf=false; }

info "Verifying checksums"
verify_targets=("$asset")
[[ $have_conf == true ]] && verify_targets+=("hoist.conf.example")
for f in "${verify_targets[@]}"; do
    expected=$(awk '{print $1}' "${tmp}/${f}.sha256")
    [[ $expected =~ ^[0-9a-f]{64}$ ]] || err "malformed SHA256 for ${f}"
    actual=$(_sha256 "${tmp}/${f}") || err "cannot compute SHA256 for ${f}"
    [[ $expected == "$actual" ]] || err "SHA256 mismatch for ${f} (expected ${expected}, got ${actual})"
done

if [[ $asset != hoist.sh ]]; then
    chmod 0755 "$tmp/$asset"
    [[ $("$tmp/$asset" --version) == "hoist $HOIST_VERSION" ]] || err "unexpected binary version"
    if [[ ${HOIST_CONFIG+x} && ! -f $HOIST_CONFIG ]]; then
        err "HOIST_CONFIG must point to an existing regular file"
    fi
    for config in "$CONFIG_DIR/hoist.conf" "$INSTALL_DIR/hoist.conf" "${HOIST_CONFIG:-}"; do
        if [[ -f $config ]]; then
            "$tmp/$asset" --check-config --config "$config" || err "migrate $config before upgrading"
        fi
    done
fi

if [[ $have_conf == true ]]; then
    info "Installing config to ${CONFIG_DIR}/"
    _sudo_if_needed "$CONFIG_DIR" mkdir -p "$CONFIG_DIR"
    _sudo_if_needed "${CONFIG_DIR}/hoist.conf.example" \
        install -m 0644 "${tmp}/hoist.conf.example" "${CONFIG_DIR}/hoist.conf.example"

    if [[ ! -e "${CONFIG_DIR}/hoist.conf" ]]; then
        info "Seeding ${CONFIG_DIR}/hoist.conf from example"
        _sudo_if_needed "${CONFIG_DIR}/hoist.conf" \
            install -m 0600 "${tmp}/hoist.conf.example" "${CONFIG_DIR}/hoist.conf"
    else
        info "${CONFIG_DIR}/hoist.conf already exists — leaving untouched"
    fi
fi

info "Installing binary to ${INSTALL_DIR}/hoist"
_sudo_if_needed "$INSTALL_DIR" mkdir -p "$INSTALL_DIR"
dest="$INSTALL_DIR/hoist"
[[ ! -L $dest && ! -d $dest ]] || err "refusing invalid destination: $dest"
if [[ $asset != hoist.sh && -f $dest ]]; then
    _sudo_if_needed "$dest.previous" install -m 0755 "$dest" "$dest.previous"
    info "Saved previous executable to $dest.previous"
fi
stage=$(_sudo_if_needed "$INSTALL_DIR" mktemp "$INSTALL_DIR/.hoist.XXXXXX")
_sudo_if_needed "$INSTALL_DIR" install -m 0755 "$tmp/$asset" "$stage"
_sudo_if_needed "$INSTALL_DIR" mv -f "$stage" "$dest"

echo
info "Hoist installed successfully."
"${INSTALL_DIR}/hoist" --version 2>/dev/null || true
echo
echo "Next steps:"
if [[ $have_conf == true ]]; then
    echo "  - Review/edit ${CONFIG_DIR}/hoist.conf"
else
    echo "  - This release didn't ship hoist.conf.example as an asset; grab it from"
    echo "    https://github.com/${HOIST_REPO}/blob/master/hoist.conf.example and place it at"
    echo "    ${CONFIG_DIR}/hoist.conf if you want a system-wide config"
fi
echo "  - Add com.sumguy.hoist.* labels to containers you want managed"
echo "  - Docs: https://github.com/${HOIST_REPO}#usage"

if [[ -t 0 && -t 1 && "${HOIST_NONINTERACTIVE:-0}" != 1 ]]; then
    echo
    _setup_ans=""
    read -rp "Install a scheduled run for hoist now? [y/N] " _setup_ans || true
    if [[ $_setup_ans == [yY] ]]; then
        if [[ $asset != hoist.sh && $CONFIG_DIR != /etc/hoist ]]; then
            exec "$dest" --cron install --config "${HOIST_CONFIG:-$CONFIG_DIR/hoist.conf}"
        fi
        exec "$dest" --cron install
    fi
fi
