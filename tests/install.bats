#!/usr/bin/env bats

setup(){
 unset HOIST_CONFIG HOIST_TEST_ASSET
 export INSTALL_DIR="$BATS_TEST_TMPDIR/bin" CONFIG_DIR="$BATS_TEST_TMPDIR/etc"
 export HOIST_NONINTERACTIVE=1 HOIST_VERSION=v2.2.1
 mkdir "$INSTALL_DIR" "$CONFIG_DIR"
 export PATH="$INSTALL_DIR:$PATH"
 cat >"$INSTALL_DIR/curl" <<'CURL'
#!/usr/bin/env bash
if [[ ${!#} == */releases/latest ]]; then
    printf '%s' "https://github.com/KingPin/hoist/releases/tag/$LATEST_TAG"
    exit 0
fi
while [[ "$1" != "-o" ]];do shift;done
file=$2
asset=${3##*/}
echo "$asset" >>"$CONFIG_DIR/downloads"
case "$asset" in
 *.sha256) sha256sum "${file%.sha256}" >"$file";;
 *.example) echo "# example" >"$file";;
 *) if [[ -n $HOIST_TEST_ASSET ]];then
      cp "$HOIST_TEST_ASSET" "$file"
      printf 200
      exit 0
    fi
    cat >"$file" <<'BIN'
#!/usr/bin/env bash
if [[ $1 == --check-config ]];then
 [[ ! -f $3 ]] || ! grep -q 'unsupported' "$3"
elif [[ $1 == --cron ]];then
 printf '%s\n' "$@" >"$CONFIG_DIR/cron.args"
else
 echo "hoist ${HOIST_VERSION:-$LATEST_TAG}"
fi
BIN
 ;;
esac
if [[ -n $BAD_DOWNLOAD && $asset == *.sha256 ]];then echo bad >"$file";fi
printf 200
CURL
 chmod +x "$INSTALL_DIR/curl"
 installer="$BATS_TEST_DIRNAME/../install.sh"
}
@test "pinned v1 seeds private configuration" {
 export HOIST_VERSION=v1.9.2
 run bash "$installer"
 [ "$status" -eq 0 ]
 grep -qx hoist.sh "$CONFIG_DIR/downloads"
 [ "$(stat -c '%a' "$CONFIG_DIR/hoist.conf")" = 600 ]
}
@test "interactive Go scheduling respects a custom config directory and explicit overrides" {
 export HOIST_NONINTERACTIVE=0 installer
 for config in "$CONFIG_DIR/hoist.conf" "$BATS_TEST_TMPDIR/explicit config"; do
    if [[ $config != "$CONFIG_DIR/hoist.conf" ]]; then
        export HOIST_CONFIG="$config"
        touch "$config"
    fi
    run script -qe -c 'bash "$installer"' /dev/null <<<y
    [ "$status" -eq 0 ]
    diff -u <(printf '%s\n' --cron install --config "$config") "$CONFIG_DIR/cron.args"
 done
}
@test "v2 selects an architecture asset and preserves rollback and config" {
 echo old >"$INSTALL_DIR/hoist"
 echo kept >"$CONFIG_DIR/hoist.conf"
 run bash "$installer"
 [ "$status" -eq 0 ]
 grep -Eq '^hoist-(linux|darwin)-(amd64|arm64)$' "$CONFIG_DIR/downloads"
 grep -qx old "$INSTALL_DIR/hoist.previous"
 grep -qx kept "$CONFIG_DIR/hoist.conf"
}
@test "reject invalid config, failed checksum and unsupported architecture without replacement" {
 echo old >"$INSTALL_DIR/hoist"
 echo unsupported >"$CONFIG_DIR/hoist.conf"
 run bash "$installer"
 [ "$status" -ne 0 ]
 grep -qx old "$INSTALL_DIR/hoist"
 echo kept >"$CONFIG_DIR/hoist.conf"
 BAD_DOWNLOAD=1 run bash "$installer"
 [ "$status" -ne 0 ]
 printf '#!/bin/sh\necho unknown\n' >"$INSTALL_DIR/uname"
 chmod +x "$INSTALL_DIR/uname"
 run bash "$installer"
 [ "$status" -ne 0 ]
 grep -qx old "$INSTALL_DIR/hoist"
}

@test "explicit config must exist before replacing a working executable" {
 echo old >"$INSTALL_DIR/hoist"
 export HOIST_CONFIG="$CONFIG_DIR/missing.conf"
 run bash "$installer"
 [ "$status" -ne 0 ]
 grep -qx old "$INSTALL_DIR/hoist"
 [ ! -e "$INSTALL_DIR/hoist.previous" ]
 [ ! -e "$CONFIG_DIR/hoist.conf" ]
}

@test "real Go binary validates legacy config before a simulated schedule upgrade and rollback" {
 [[ -n ${HOIST_BIN:-} ]] || skip "set HOIST_BIN to the built Go binary"
 HOIST_VERSION=$("$HOIST_BIN" --version)
 export HOIST_VERSION="${HOIST_VERSION#hoist }"
 export HOIST_TEST_ASSET="$HOIST_BIN" HOIST_CONFIG="$CONFIG_DIR/hoist.conf"
 export HOME="$BATS_TEST_TMPDIR" XDG_CONFIG_HOME="$BATS_TEST_TMPDIR/config"
 export DOCKER_BINARY="$BATS_TEST_DIRNAME/fixtures/docker"
 touch "$HOME/compose.yaml"
 cp "$BATS_TEST_DIRNAME/../hoist.sh" "$INSTALL_DIR/hoist"
 chmod +x "$INSTALL_DIR/hoist"
 printf '#!/bin/sh\necho "$*" >> "$HOME/systemctl.calls"\n' >"$INSTALL_DIR/systemctl"
 chmod +x "$INSTALL_DIR/systemctl"
 units="$XDG_CONFIG_HOME/systemd/user"
 mkdir -p "$units"
 printf '# Managed by hoist --cron install\n[Service]\nExecStart=%s/hoist\n' "$INSTALL_DIR" >"$units/hoist.service"
 cp "$units/hoist.service" "$HOME/old.service"
 echo 'TAG=$(touch "$HOME/unexpected")' >"$HOIST_CONFIG"
 run bash "$installer"
 [ "$status" -ne 0 ]
 [[ "$output" = *'unsupported assignment'* ]]
 [ ! -e "$HOME/unexpected" ]
 cmp "$INSTALL_DIR/hoist" "$BATS_TEST_DIRNAME/../hoist.sh"
 cmp "$units/hoist.service" "$HOME/old.service"
 printf 'UPDATE_CHECK=off\nCACHE_LOCATION=%s/cache\n' "$HOME" >"$HOIST_CONFIG"
 bash "$installer"
 "$INSTALL_DIR/hoist" --dry-run
 "$INSTALL_DIR/hoist" --cron install --scope user --schedule hourly
 grep -Fq "$HOIST_CONFIG" "$units/hoist.service"
 grep -q 'enable --now hoist.timer' "$HOME/systemctl.calls"
 "$INSTALL_DIR/hoist" --cron remove --scope user
 cp "$HOME/old.service" "$units/hoist.service"
 mv "$INSTALL_DIR/hoist.previous" "$INSTALL_DIR/hoist"
 cmp "$INSTALL_DIR/hoist" "$BATS_TEST_DIRNAME/../hoist.sh"
 "$INSTALL_DIR/hoist" --dry-run
 ! grep -Ev '^(ps|inspect|image inspect|compose .* (config|ps)) ' "$HOME/calls"
}

@test "unpinned installer selects only stable tags and never silently downgrades Go to Bash" {
    unset HOIST_VERSION
    LATEST_TAG=v1.9.2 run bash "$installer"
    [ "$status" -eq 0 ]
    grep -qx hoist.sh "$CONFIG_DIR/downloads"
    LATEST_TAG=v2.2.1 run bash "$installer"
    [ "$status" -eq 0 ]
    grep -Eq '^hoist-(linux|darwin)-(amd64|arm64)$' "$CONFIG_DIR/downloads"
    echo binary > "$INSTALL_DIR/hoist"
    for tag in v1.9.2 v2.0.0-rc.7 v2.bad; do
        LATEST_TAG="$tag" run bash "$installer"
        [ "$status" -ne 0 ]
        grep -qx binary "$INSTALL_DIR/hoist"
    done
}
