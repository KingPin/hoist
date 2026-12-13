# Tests

## Go candidate

From the repository root run the unit tests and shared CLI contracts. The CLI fixtures replace Docker and HTTP commands and use an isolated config and cache.

```sh
go test -race ./...
go vet ./...
preview=$(mktemp -d)
go build -o "$preview/hoist" ./cmd/hoist
HOIST_BIN="$preview/hoist" tests/bats/bin/bats tests/cli.bats
```

`tests/install.bats` uses local release fixtures. The [CI workflow](../.github/workflows/test.yml) creates a fresh nested Docker daemon for `go test -count=1 -tags=integration ./tests/integration -v`. This test mutates images and projects. Only supply `HOIST_TEST_DOCKER_HOST` for a disposable daemon. A skipped test does not satisfy the release gate.

## Bash reference

Unit tests for `hoist.sh`'s pure functions, using [bats-core](https://github.com/bats-core/bats-core)
(vendored as a git submodule under `tests/bats`).

`hoist.sh` guards its entry point with `[[ "${BASH_SOURCE[0]}" == "${0}" ]]`, so the
test helper can `source` it to exercise individual functions without running the tool.

## Running

```bash
git submodule update --init --recursive   # first time, to fetch bats
tests/bats/bin/bats tests/
```

## Coverage

- `semver.bats` — version comparison and constraint satisfaction
- `maintenance_window.bats` — maintenance-window predicate
- `argparse.bats` — CLI flag parsing and TAG normalization
- `bool.bats` — boolean label normalization
