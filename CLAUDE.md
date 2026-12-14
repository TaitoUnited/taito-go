# Taito CLI, Go version

The Go rewrite of Taito CLI, imported from the `taito-go` branch of TaitoUnited/taito-cli at commit `190047b4`. The Bash version (Taito CLI 1.x) stays in the taito-cli repository and is out of scope here.

Read first: [README.md](README.md), [REMAINING-WORK.md](REMAINING-WORK.md) (the list of open work) and the contributor pages in `docs/src/content/docs/contributing/` (development-setup, architecture, testing, writing-documentation, release-process).

## Layout

- `cmd/taito`: entry point; calls `cli.Main`. `make build` writes `bin/taito-go` and the Linux runtime `bin/taito-go-linux`.
- `internal/cliname`: the command name, `taito-go` while Taito CLI 1.x (`taito`) is still in use. Help, examples, messages and the generated reference take it from `cliname.Command` (`rootName` in `internal/cli` and `internal/docgen`); never write `taito COMMAND` in a user-facing string. The compatibility runtime names the command with `commandName()` (`internal/bridge/command.go`), which is `taito` under a 1.x launcher.
- `internal/cli`: cobra command tree, routing, help, plans. The only package that may import `internal/bridge` (depguard).
- `internal/shortform`: the table of short forms (`db connect:dev`) and their parser. Help, completion and the reference page are generated from it; a short form only expands to a long command, so add the command first and then its row.
- `internal/project`: the `taito.yaml` model, validation, `config migrate`.
- `internal/ops`: turns the resolved configuration into command plans. Provider packages (`internal/compose`, `kube`, `database`, `terraform`, `helm`, …) build the tool calls.
- `internal/process`: runs every external program; tests use the recording runner in `internal/process/processtest`.
- `internal/ui`: formats what Taito itself prints, on Lip Gloss. Commands describe their output as its blocks (`Heading`, `Text`, `Note`, `Fields`, `Table`, `Bullets`, `Numbered`, `Tree`) with a `Tone` for meaning, and print them with `ui.Write`; they hold no colours, escape codes or column maths. Add a block there when none fits.
- `internal/bridge`: the compatibility runtime that runs 1.x commands. Bump `ContractVersion` in `contract.go` when what Bash and Go exchange changes.
- `internal/docgen`: generates the reference pages and JSON Schemas.
- `pkg/ext`: the public extension SDK.
- `legacy/`: the 1.x Bash runtime and plugins, still run by the Go binary through `internal/bridge`.
- `docs/`: the Astro Starlight docs site. `reference/cli/`, `reference/config/` and `public/schema/` are generated; never edit them by hand. The terminal samples in `src/samples/` come from `python3 docs/scripts/samples.py` (after `make build`). The voice and page templates are in `contributing/writing-documentation.mdx`; follow them.
- `test/`: smoke, preview and catalogue scripts. `release/`, `docker/`: archives and tools images.

## Rules

- **Commits:** conventional commit messages, no attribution lines.
- **Testing:** Go unit tests, mocked tools, Bats sandboxes, and the integration suite (`make test-integration`), which runs real tools against backends in local Docker containers. Never run commands that could reach real clouds, remote clusters or shared databases; pulling public test images is fine. The one exception, approved by the owner on 2026-12-14: the Google Cloud project `taito-teemu-sandbox`, a sandbox for end-to-end tests. Reach it only through the gcloud directory `~/.config/gcloud-taito-go` (`CLOUDSDK_CONFIG`, and `GOOGLE_APPLICATION_CREDENTIALS` for Terraform), check the project and account before changing anything, label what you create with `taito-e2e`, and remove what a test run leaves behind. The legacy suites (`./test/all SUITE` other than `smoke`) are off limits.
- **Go style:** code must pass `make lint`, including the `wsl_v5` spacing rule and the golines wrapping at 100 columns (a tab counts as 4). Run `make fmt` before committing; it applies both. Where a mechanical wrap reads badly, restructure by hand, for example by moving a long composite literal out of an `if` into a variable.
- **Docs:** the docs describe the Go version as it will be released: write decided behaviour as if it were done, and list what is not true yet under "Docs ahead of the code" in `REMAINING-WORK.md`. Providers not verified against the real service carry an Experimental badge. Links meant for 1.x users deliberately point to taito-cli and taitounited.github.io/taito-cli; leave them.
- **REMAINING-WORK.md:** keep it current. Remove items you finish and add any you find.
- **Owner decisions:** ask before publishing anything: the tools image (the repository variable `PUBLISH_TOOLS_IMAGE`) or a release tag. The docs site deploys on every push to `main` that changes the docs and stays hidden from search engines until the owner sets the repository variable `DOCS_INDEXING` to `on`; ask before opening it to search engines.

## Checks before each commit

Run the ones that cover what you changed.

- **Go:** `gofmt -l .`, `go build ./...`, `make lint`, `go test -race ./...`
- **Full suite:**

  ```sh
  make verify < /dev/null > verify.log 2>&1
  grep -E '^not ok|FAIL|Error' verify.log
  ```

  It needs `bats` on `PATH` (`brew install bats-core`) and skips the Bats suites without it: if `verify.log` says `Skipping Bats tests`, ask the owner. `verify.log` is ignored by Git.

- **Integration, after changing a command that the suite covers** (the `database`, `environment`, `terraform`, `kubernetes`, `helm`, `secret`, `compose` and `task` commands so far): `make test-integration`. It needs Docker.
- **Catalogue and preview:** `./test/catalogue --check` and `bash test/go-preview`
- **Docs, in `docs/`:** `npm run build` (it validates links), `npx astro check`, `npm run lint`, `npm run format:check`
- **After changing commands, flags or the config model:** `make docs`. A test (`TestReferenceIsCurrent`) fails when the generated reference is out of date.
