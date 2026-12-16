setup() {
    bats_require_minimum_version 1.5.0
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
    run grep -Ev '^(ps|inspect|manifest inspect|image inspect|compose .* (config|ps)) ' "$HOME/calls"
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

@test "JSON preserves warnings and writes structured errors and atomic metrics" {
    printf 'LOG_FORMAT=json\nLOG_LEVEL=error\nLOG_FILE=%s/log\nMETRICS_FILE=%s/metrics.prom\n' "$HOME" "$HOME" >> "$HOIST_CONFIG"
    run "$HOIST_BIN" --json --only absent
    [ "$status" -eq 0 ]
    jq -e '.warnings[0]|contains("absent")' <<< "$output"
    FAIL_PULL=1 run --separate-stderr "$HOIST_BIN" --json
    [ "$status" -eq 1 ]
    jq -e '.success==false and .services[0].status=="update_failed"' <<< "$output"
    jq -se 'any(.[]; .level=="ERROR")' "$HOME/log"
    grep -qx 'hoist_last_run_success 0' "$HOME/metrics.prom"
    grep -qx 'hoist_updates_failed 1' "$HOME/metrics.prom"
}

@test "diagnostics do not mutate and never print configured secrets" {
    printf 'GLOBAL_SLACK_WEBHOOK=https://example.invalid/secret\nGLOBAL_MATRIX_TOKEN=secret\n' >> "$HOIST_CONFIG"
    for mode in --show-config --list --explain --history --pending; do
        run "$HOIST_BIN" "$mode" --json
        [ "$status" -eq 0 ]
        jq -e . <<< "$output"
        [[ "$output" != *secret* ]]
    done
    [ ! -e "$HOME/cache" ]
    [ ! -e "$HOME/up" ]
}

@test "verbose identifies preflight and quiet suppresses unchanged output" {
    touch "$HOME/up"
    run "$HOIST_BIN" --verbose --no-color
    [ "$status" -eq 0 ]
    [[ "$output" == *preflight* && "$output" == *"Up to date"* && "$output" != *$'\033'* ]]
    run "$HOIST_BIN" --quiet
    [ "$status" -eq 0 ]
    [ -z "$output" ]
}

@test "service counts, explanations and version history use operator-friendly output" {
    run "$HOIST_BIN" --verbose
    [ "$status" -eq 0 ]
    [[ "$output" == *'1 container across 1 service'* && "$output" != *'1 replicas'* && "$output" != *'1 services'* ]]
    run "$HOIST_BIN" --history
    [[ "$output" == *'1.2.2'* && "$output" == *'1.2.3'* ]]
    run "$HOIST_BIN" --explain
    [[ "$output" == *'Update enabled'* && "$output" != *'update=true'* ]]
}

@test "RC3 identifies the registry backend and preserves read-only output modes" {
    run "$HOIST_BIN" --check --parallel 4 --verbose
    [ "$status" = 0 ]
    [[ "$output" == *"Parallelism: 4"* && "$output" == *"demo/web: Docker CLI"* ]]
    [[ "$output" == *"running 1.2.2"* ]]
    run "$HOIST_BIN" --check --verbose --json
    [ "$status" = 0 ]
    jq -e '(.services[0].image_id | length == 71) and (.phase_ms | has("check") and has("preflight"))' <<<"$output"
    for pass in 1 2; do
        run "$HOIST_BIN" --doctor
        [ "$status" = 0 ]
        [[ "$output" == *"AUTO-ROLLBACK"* && "$output" == *"0 errors"* ]]
    done
    [ ! -e "$HOME/cache" ]
    [ ! -e "$HOME/up" ]
}

@test "live and retry JSON distinguish acknowledged events from services" {
    touch "$HOME/up"
    run "$HOIST_BIN" --json
    [ "$status" -eq 0 ]
    jq -e '.notified == 0 and .notifications == {delivered:0,pending:0,failed:0,notified:0,rate_limited:[]}' <<<"$output"
    run "$HOIST_BIN" --retry-notify --json
    [ "$status" -eq 0 ]
    jq -e '.success and .delivered == 0 and .pending == 0' <<<"$output"
}

@test "RC4 preflight differentiates local builds and drift before any registry calls" {
    for mode in --explain --check --dry-run; do
        PREFLIGHT=local run "$HOIST_BIN" "$mode" --json
        [ "$status" = 0 ]
        jq -e '.services[0].status == "local_build"' <<<"$output"
        PREFLIGHT=drift run "$HOIST_BIN" "$mode"
        [ "$status" = 1 ]
        [[ "$output" == *"Blocked"* && "$output" == *"tracked test:latest, resolved changed:v2"* ]]
    done
    PREFLIGHT=local run "$HOIST_BIN" --doctor
    [[ "$output" == *"local build"* ]]
    PREFLIGHT=drift run "$HOIST_BIN" --doctor
    [[ "$output" == *"blocked"* && "$output" == *"changed:v2"* ]]
    [ ! -e "$HOME/cache" ]
    run grep -E '^(pull |manifest |.* up -d)' "$HOME/calls"
    [ "$status" = 1 ]
}

@test "an interruption on a stopped service also blocks previews of running peers" {
    mkdir -m 700 "$HOME/cache"
    echo '{"Phase":"deploy","Candidate":"new"}' >"$HOME/cache/service-stopped.json"
    for mode in --explain --dry-run; do
        run --separate-stderr "$HOIST_BIN" "$mode" --json
        [ "$status" = 1 ]
        jq -e '.services[0].status == "blocked" and (.error | contains("service-stopped.json"))' <<<"$output"
    done
}

@test "dry-run reports readiness concisely unless verbose is requested" {
    run "$HOIST_BIN" --dry-run
    [ "$status" = 0 ]
    [[ "$output" == *Ready* && "$output" != *preflight* && "$output" != *"Phase times"* ]]
    run "$HOIST_BIN" --dry-run --verbose
    [ "$status" = 0 ]
    [[ "$output" == *preflight* && "$output" == *"Phase times"* ]]
}

@test "doctor flags implicit rollback once and respects an explicit opt-out" {
    run "$HOIST_BIN" --doctor --json
    [ "$status" = 0 ]
    jq -e 'any(.[]; .check=="rollback" and .status=="warning")' <<< "$output"
    printf 'ROLLBACK_DEFAULT=false\n' >> "$HOIST_CONFIG"
    run "$HOIST_BIN" --doctor --json
    [ "$status" = 0 ]
    jq -e 'all(.[]; .check!="rollback") and any(.[]; .check=="demo/web" and .status=="ok" and .service.auto_rollback=="disabled")' <<< "$output"
}

@test "service failures reach stderr exactly once and preserve exit status" {
    for mode in --check --dry-run --explain --quiet; do
        PREFLIGHT=drift run --separate-stderr "$HOIST_BIN" "$mode"
        [ "$status" = 1 ]
        [ "$(grep -c 'Compose image mismatch' <<<"$stderr")" = 1 ]
        [[ "$output" != *"Compose image mismatch"* && "$stderr" == *"demo/web"* && "$stderr" == *"config --images"* ]]
    done
    FAIL_PS=1 run --separate-stderr "$HOIST_BIN" --dry-run
    [ "$status" = 1 ]
    [[ "$stderr" == *"docker ps"* ]]
}

@test "RC6 separates registry work from discovery, filtering and policy" {
    run "$HOIST_BIN" --check
    [ "$status" = 0 ]
    [[ "$output" == *"1 discovered · 1 selected · 1 checked"* && "$output" == *"1 available"* ]]
    DECISION=false run "$HOIST_BIN" --check --verbose
    [ "$status" = 0 ]
    [[ "$output" == *"1 discovered · 0 selected · 0 checked"* && "$output" == *"1 disabled"* && "$output" != *"Neither update"* ]]
    DECISION=false run "$HOIST_BIN" --explain
    [[ "$output" == *"Neither update nor notify enabled"* ]]
    PREFLIGHT=local run "$HOIST_BIN" --check
    [[ "$output" == *"1 discovered · 1 selected · 0 checked"* && "$output" == *"1 local build"* ]]
    run "$HOIST_BIN" --check --exclude web --json
    jq -e '.services == [] and .summary == {discovered:1, filtered:1, selected:0, checked:0, disabled:0, local_build:0}' <<< "$output"
    [ ! -e "$HOME/cache" ]
}

@test "temporary holds persist across invocations without pulling or overriding label pauses" {
    run "$HOIST_BIN" --hold web --for 24h --json
    [ "$status" = 0 ]
    jq -e '.target=="demo/web" and .until!=null' <<< "$output"
    run "$HOIST_BIN" --explain --json
    [ "$status" = 0 ]
    jq -e '.services[0] | .status=="paused" and (.reason | startswith("Temporary hold until"))' <<< "$output"
    "$HOIST_BIN"
    "$HOIST_BIN" --unhold demo/web
    PAUSED=2099-01-01 "$HOIST_BIN"
    ! grep -q '^pull ' "$HOME/calls"
    "$HOIST_BIN"
    [ -e "$HOME/up" ]
}

@test "disk threshold blocks pulls before transfer" {
    echo MIN_FREE_SPACE_MB=2147483647 >> "$HOIST_CONFIG"
    run --separate-stderr "$HOIST_BIN" --doctor --json
    [ "$status" = 1 ]
    jq -e 'any(.[]; .check=="disk" and .status=="error")' <<< "$output"
    run --separate-stderr "$HOIST_BIN" --json
    [ "$status" = 1 ]
    jq -e '.summary.checked==0 and .services[0].status=="blocked" and (.services[0].reason | contains("Docker free space"))' <<< "$output"
    ! grep -q '^pull ' "$HOME/calls"
    [ ! -e "$HOME/up" ]
}
