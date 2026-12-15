# Local tests

Run `make verify` for the linter, the Go tests and the preview tests. None of them reaches a cloud or needs Docker.

`./test/go-preview` builds `taito-go` into a temporary directory and runs it with mocked executables: the GitHub Action argument parser, `config migrate` on a fixture project of Taito CLI (Bash), tasks, the Compose commands and a plugin with hooks, steps, a command and a secret store. It also runs `test/go-native-providers`, which checks configuration, plans and execution of the provider commands against recorded tool calls. The plugin part needs `jq` and is skipped without it.

Run `./test/package-preview` with the pinned release compiler to build and checksum the preview archives and check installation, upgrade and rollback in an isolated directory. `./test/github-action` installs such an archive the way the GitHub Action does. Both package the last commit, not the work tree.

`make test-integration` runs `taito-go` with real tools against backends in local Docker containers: databases, a k3s cluster, Terraform with local state and Docker Compose. It pulls public images and reaches no cloud.

`make test-e2e-gcp` runs the end-to-end suite against the Google Cloud sandbox of `examples/gcp-cloud-run`: the example itself, and `test/e2e/testdata/bash-gcp`, a project of Taito CLI (Bash) that the suite migrates with `config migrate --write` and then applies, deploys and destroys. It needs the credentials of that sandbox; see the [testing page](../docs/src/content/docs/contributing/testing.mdx).
