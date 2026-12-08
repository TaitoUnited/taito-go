# Local tests

Run `make verify` for Go, smoke, and all mocked Bats checks. Install Bats with `brew install bats-core` on macOS and make sure `jq` is available. If Bats is missing, `make verify` prints a skip. Run `make test-bats` to require and run the Bash suite.

Run `make test-parity` to compare mocked Bash and Go tool calls. Each case in `test/parity-cases` defines a `parity_run` function and writes its tool calls to `TAITO_PARITY_LOG`. Add paired `.bash.calls` and `.go.calls` files for a deliberate difference and a `.status` file for an expected failure.

Run `test/catalogue` when legacy handlers change. `make verify` checks the generated inventory. [Migration status](../docs/migration-status.md)

Run `./test/verify` from the repository root with Go, Bash, and Git installed. It checks Go formatting, runs `go vet` and `go test`, and runs both local smoke suites. Add `--providers` with Bats and jq installed to run the mocked Docker build, Cloud Run, Compose, Kubernetes, Terraform, and Helm regression tests.

Run `./test/verify --staticcheck` for the additional Go analysis. Install the checked version with `go install honnef.co/go/tools/cmd/staticcheck@v0.8.2` and put it on your PATH.

Run `./test/package-preview` with the pinned release compiler to build and checksum the preview archives and check installation, upgrade, and rollback in an isolated directory.

From the repository root, run `./test/all smoke` as a regular user with Bash and Git available. The smoke suite uses this checkout and a temporary project. It checks host completion and descriptions, help and project extension dispatch through the container entry point, and local Git staging without Docker or cloud credentials.

Run `./test/go-preview` to compare the launchers with mocked executables. It also checks native configuration, planning, and execution through `test/go-native-providers`.

Run `./test/compose-preview` for an opt-in smoke test against Docker Compose. Build both binaries as described in the [development setup](../www/src/content/docs/contributing/development-setup.mdx#taito-cli-1x-commands) and have the Taito CLI image cached locally. The test runs both launchers against two services with networking disabled. It checks lifecycle and one-off commands, piped input, exit codes, file transfers, logs, environment-specific overrides, and volume behavior.

Run `./test/all SUITE` to select an integration suite. Review its commands and configuration first. The legacy suites use the installed `taito` and some can deploy or destroy resources. Running `./test/all` with no arguments runs every suite.
