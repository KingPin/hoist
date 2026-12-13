setup() {
    export HOME="$BATS_TEST_TMPDIR" HOIST_CONFIG="$BATS_TEST_TMPDIR/hoist.conf"
    export DOCKER_BINARY="$BATS_TEST_DIRNAME/fixtures/docker" PATH="$HOME:$PATH"
    printf 'CACHE_LOCATION=%s/cache\nHEALTHCHECKS_PING_URL=http://localhost/test\nUPDATE_CHECK=update\n' "$HOME" > "$HOIST_CONFIG"
    printf '#!/bin/sh\ntouch "$HOME/network"\nexit 1\n' > "$HOME/curl"
    chmod +x "$HOME/curl"
    touch "$HOME/compose.yaml"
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
            if [[ -n ${HOIST_BIN:-} ]]; then
                [[ "$output" = *'1 ready to update, 0 ready to notify'* ]]
            else
                [[ "$output" = *'1 eligible to update, 0 eligible to notify'* ]]
            fi
        else
            [[ "$output" = *'test:latest'* ]]
        fi
        [ ! -e "$HOME/network" ]
        [ ! -e "$HOME/cache" ]
        ! grep -Ev '^(ps|inspect|image inspect|compose .* (config|ps)) ' "$HOME/calls"
    done
}

@test "preview surfaces unavailable Docker daemon" {
    FAIL_PS=1 run "$bin" --dry-run
    [ "$status" = 1 ]
}

live_fixture() {
    export DOCKER_BINARY="$BATS_TEST_DIRNAME/fixtures/live-docker"
    touch "$HOME/compose.yaml"
    printf 'UPDATE_CHECK=off\nHEALTHCHECKS_PING_URL=\nPRUNE_IMAGES=false\n' >> "$HOIST_CONFIG"
}

@test "live updates once and detects unchanged service next run" {
    live_fixture
    run "$bin"
    [ "$status" = 0 ]
    [[ "$output" = *"1 updated"* ]]
    [ -e "$HOME/up" ]
    run "$bin"
    [ "$status" = 0 ]
    if [[ -n ${HOIST_BIN:-} ]]; then
        [[ "$output" = *"1 up to date"* && "$output" != *": pull "* ]]
    else
        [[ "$output" = *"1 no-change"* ]]
    fi
    [ "$(grep -c 'up -d' "$HOME/calls")" = 1 ]
}

@test "live policy holds and pull failures never recreate services" {
    live_fixture
    PIN='>2' run "$bin"
    [ "$status" = 0 ]
    [[ "$output" = *"1 constraint-blocked"* ]]
    PAUSED=2099-01-01 run "$bin"
    [ "$status" = 0 ]
    [[ "$output" = *"1 paused"* ]]
    FAIL_PULL=1 run "$bin"
    [ "$status" = 1 ]
    [ ! -e "$HOME/up" ]
}
