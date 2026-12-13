#!/usr/bin/env bats

setup(){
 export INSTALL_DIR="$BATS_TEST_TMPDIR/bin" CONFIG_DIR="$BATS_TEST_TMPDIR/etc"
 export HOIST_NONINTERACTIVE=1 HOIST_VERSION=v2.0.0-rc.1
 mkdir "$INSTALL_DIR" "$CONFIG_DIR"
 export PATH="$INSTALL_DIR:$PATH"
 cat >"$INSTALL_DIR/curl" <<'CURL'
#!/usr/bin/env bash
while [[ "$1" != "-o" ]];do shift;done
file=$2
asset=${3##*/}
echo "$asset" >>"$CONFIG_DIR/downloads"
case "$asset" in
 *.sha256) sha256sum "${file%.sha256}" >"$file";;
 *.example) echo "# example" >"$file";;
 *) cat >"$file" <<'BIN'
#!/usr/bin/env bash
if [[ $1 == --check-config ]];then
 [[ ! -f $3 ]] || ! grep -q 'unsupported' "$3"
else
 echo "hoist $HOIST_VERSION"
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
