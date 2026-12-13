setup() {
    [[ -n ${HOIST_BIN:-} ]] || skip "set HOIST_BIN to the Go candidate"
    export HOME="$BATS_TEST_TMPDIR" HOIST_CONFIG="$BATS_TEST_TMPDIR/hoist.conf"
    export DOCKER_BINARY="$BATS_TEST_DIRNAME/fixtures/live-docker"
    printf 'UPDATE_CHECK=off\nCACHE_LOCATION=%s/cache\n' "$HOME" > "$HOIST_CONFIG"
    touch "$HOME/compose.yaml"
}

@test "registry check compares metadata without changing state" {
    for expected in available no_change; do
        run "$HOIST_BIN" --check --json
        [ "$status" -eq 0 ]
        jq -e --arg expected "$expected" '.services[0].status == $expected' <<< "$output"
        [ ! -e "$HOME/cache" ]
        touch "$HOME/up"
    done
    grep -qx 'manifest inspect test:latest' "$HOME/calls"
    run grep -Ev '^(ps|inspect|manifest inspect|image inspect) ' "$HOME/calls"
    [ "$status" -eq 1 ]
}

@test "list reports health and version without pulling images" {
    export DOCKER_BINARY="$BATS_TEST_DIRNAME/fixtures/docker"
    run "$HOIST_BIN" --list --verbose
    [ "$status" -eq 0 ]
    [[ "$output" = *"healthy"* && "$output" = *"1.2.2"* ]]
    run grep -Ev '^(ps|inspect) ' "$HOME/calls"
    [ "$status" -eq 1 ]
}

@test "manual rollback retains private image tags and skips registry pulls" {
    printf 'KEEP_PREVIOUS_IMAGES=2\n' >> "$HOIST_CONFIG"
    "$HOIST_BIN"
    [ -e "$HOME/up" ]
    grep -Eq '^image tag sha256:[0-9a-f]{64} hoist-retained:[0-9a-f]{64}$' "$HOME/calls"
    : > "$HOME/calls"
    "$HOIST_BIN" --rollback demo/web --force
    [ ! -e "$HOME/up" ]
    run grep -Eq '(^(pull|login) |^image prune)' "$HOME/calls"
    [ "$status" -eq 1 ]
    run "$HOIST_BIN"
    [ "$status" -eq 1 ]
    [ ! -e "$HOME/up" ]
    printf 'KEEP_PREVIOUS_IMAGES=0\n' >> "$HOIST_CONFIG"
    "$HOIST_BIN" --retry demo/web --force
    [ -e "$HOME/up" ]
    grep -Eq '^image rm --no-prune hoist-retained:[0-9a-f]{64}$' "$HOME/calls"
}
