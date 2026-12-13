setup() {
    export HOME="$BATS_TEST_TMPDIR" HOIST_CONFIG="$BATS_TEST_TMPDIR/hoist.conf"
    export DOCKER_BINARY="$BATS_TEST_DIRNAME/fixtures/docker" PATH="$HOME:$PATH"
    printf 'CACHE_LOCATION=%s/cache\nHEALTHCHECKS_PING_URL=http://localhost/test\nUPDATE_CHECK=update\n' "$HOME" > "$HOIST_CONFIG"
    printf '#!/bin/sh\ntouch "$HOME/network"\nexit 1\n' > "$HOME/curl"
    chmod +x "$HOME/curl"
    bin="${HOIST_BIN:-$BATS_TEST_DIRNAME/../hoist.sh}"
}

@test "preview rejects empty argv before dry-run" {
    run "$bin" "" --dry-run
    [ "$status" = 2 ]
    [ ! -e "$HOME/calls" ]
}

@test "preview version is one line" {
    run "$bin" --version
    [ "$status" = 0 ]
    [ "${#lines[@]}" = 1 ]
}

@test "preview preserves label precedence without live side effects" {
    for mode in --dry-run --list --status; do
        run "$bin" "$mode"
        [ "$status" = 0 ]
        if [[ $mode = --dry-run ]]; then
            [[ "$output" = *'1 eligible to update, 0 eligible to notify'* ]]
        else
            [[ "$output" = *'test:latest'* ]]
        fi
        [ ! -e "$HOME/network" ]
        [ ! -e "$HOME/cache" ]
        ! grep -Ev '^(ps|inspect) ' "$HOME/calls"
    done
}

@test "preview surfaces unavailable Docker daemon" {
    FAIL_PS=1 run "$bin" --dry-run
    [ "$status" = 1 ]
}
