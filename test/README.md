# Local tests

Run `make verify` for Go, smoke, and all mocked Bats checks. Install Bats with `brew install bats-core` on macOS and make sure `jq` is available. If Bats is missing, `make verify` prints a skip. Run `make test-bats` to require and run the Bash suite.

Run `test/catalogue` when legacy handlers change. `make verify` checks the generated inventory. [Migration status](migration-status.md)

`make test-bats` runs `./test/verify`, which builds taito into a temporary directory and runs the Bats files under `legacy/plugins`: the mocked Docker build, Cloud Run, Compose, Kubernetes, Terraform, and Helm regression tests. It needs Bats and jq.

Run `./test/package-preview` with the pinned release compiler to build and checksum the preview archives and check installation, upgrade, and rollback in an isolated directory.

From the repository root, run `./test/all smoke` as a regular user with Bash and Git available. The smoke suite uses this checkout and a temporary project. It checks host completion and descriptions, help and project extension dispatch through the container entry point, and local Git staging without Docker or cloud credentials.

Run `./test/go-preview` to compare the launchers with mocked executables. It also checks native configuration, planning, and execution through `test/go-native-providers`.

Run `./test/compose-preview` for an opt-in smoke test against Docker Compose. Build both binaries as described in the [development setup](../docs/src/content/docs/contributing/development-setup.mdx#taito-cli-1x-commands) and have the Taito CLI image cached locally. The test runs both launchers against two services with networking disabled. It checks lifecycle and one-off commands, piped input, exit codes, file transfers, logs, environment-specific overrides, and volume behavior.

Run `./test/all SUITE` to select an integration suite. Review its commands and configuration first. The legacy suites use the installed `taito` and some can deploy or destroy resources. `./test/all` without a suite name lists the suites and runs none.
