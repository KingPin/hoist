# Verifying Hoist

## Native builds and isolated updates

The [test workflow](../.github/workflows/test.yml) runs Go tests with the race detector on Linux and macOS, each on amd64 and arm64. The [GitHub-hosted runner labels](https://docs.github.com/en/actions/reference/runners/github-hosted-runners) select each architecture. Linux amd64 also runs the Bash suite, executable compatibility tests, installer rehearsal, fuzzing and benchmarks. The three additional native runners check their platform before building and executing the CLI.

Live Compose tests run on a separate Linux runner with a fresh privileged Docker-in-Docker container. The nested daemon listens on a loopback-only port. The job has read-only repository access and no release credentials. Use only a disposable daemon for the [integration suite](../tests/integration/deploy_test.go). A skip does not count as a successful deployment test.

## Local fuzzing and benchmarks

Run these from the repository root with Go 1.23 or newer. Increase the time budget for longer fuzzing sessions. The ordinary unit suite also replays seed inputs and saved regressions.

```sh
go test -race ./...
for pkg in config scheduler semver engine; do
  go test -run='^$' -fuzz='^Fuzz' -fuzztime=3s -parallel=2 "./internal/$pkg"
done
go test -run='^$' -bench='^BenchmarkFleetPlan$' -benchmem -count=5 ./internal/engine
```

The benchmark measures only in-memory planning of 10, 100 and 1,000 services with one replica each. Compare time and allocations on the same hardware and Go version. Docker and registry latency are outside this measurement.

## Release provenance

Starting with the next v2 tag after RC1, the [release workflow](../.github/workflows/release.yml) scans the four compiled binaries together with [Syft](https://github.com/anchore/sbom-action), publishes an SPDX JSON inventory, and verifies all checksums again after artifact transfer. [GitHub build provenance](https://github.com/actions/attest) binds the hashes of the executables, inventory, example config and checksum files to the release workflow. The inventory describes Hoist itself and excludes container images managed by Hoist.

For a published release, set `tag` to the exact release and `asset` to your OS and architecture. In a fresh directory with an authenticated GitHub CLI, verify the executable and inventory before installation.

```sh
set -e
tag=v2.0.0-rc.7
asset=hoist-linux-amd64
gh release download "$tag" --repo KingPin/hoist --pattern "$asset" --pattern hoist.spdx.json
for file in "$asset" hoist.spdx.json; do
  gh attestation verify "$file" --repo KingPin/hoist \
    --source-ref "refs/tags/$tag" \
    --signer-workflow KingPin/hoist/.github/workflows/release.yml
done
```

RC1 predates this workflow. Its published checksums remain available, but it has no retroactive provenance or inventory.
