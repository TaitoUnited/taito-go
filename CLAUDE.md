# Taito Go

Taito Go is the Go rewrite of Taito CLI, imported from the `taito-go` branch of TaitoUnited/taito-cli at commit `190047b4`. The Bash version, Taito CLI (Bash), stays in the taito-cli repository and is out of scope here.

Read first: [README.md](README.md), the work files in `work/` (see "Work files" below) and the contributor pages in `docs/src/content/docs/contributing/` (development-setup, architecture, testing, writing-documentation, release-process).

## Layout

- `cmd/taito`: entry point; calls `cli.Main`. `make build` writes `bin/taito-go`.
- `internal/cliname`: the command name, `taito-go` while Taito CLI (Bash), which is `taito`, is still in use. Help, examples, messages and the generated reference take it from `cliname.Command` (`rootName` in `internal/cli` and `internal/docgen`); never write `taito COMMAND` in a user-facing string.
- `internal/cli`: cobra command tree, routing, help, plans.
- `internal/shortform`: the table of command aliases (`db connect:dev`), which the code calls short forms, and their parser. Help, completion and the reference page are generated from it; an alias only expands to a command, so add the command first and then its row.
- `internal/project`: the `taito.yaml` model, validation, `config migrate` (the `migrate*.go` files, which convert a project of the Bash version and are the only code that knows its settings).
- `internal/ops`: turns the resolved configuration into command plans. Provider packages (`internal/compose`, `kube`, `database`, `terraform`, `helm`, …) build the tool calls.
- `internal/process`: runs every external program; tests use the recording runner in `internal/process/processtest`.
- `internal/ui`: formats what Taito itself prints, on Lip Gloss. Commands describe their output as its blocks (`Heading`, `Text`, `Note`, `Fields`, `Table`, `Bullets`, `Numbered`, `Tree`) with a `Tone` for meaning, and print them with `ui.Write`; they hold no colours, escape codes or column maths. Add a block there when none fits.
- `internal/docgen`: generates the reference pages and JSON Schemas.
- `pkg/ext`: the public extension SDK.
- `docs/`: the Astro Starlight docs site. `reference/cli/`, `reference/config/` and `public/schema/` are generated; never edit them by hand. The terminal samples in `src/samples/` come from `python3 docs/scripts/samples.py` (after `make build`). The voice and page templates are in `contributing/writing-documentation.mdx`; follow them.
- `test/`: the preview script (`go-preview`, mocked tools), the package and GitHub Action checks, and the integration and end-to-end suites. `release/`, `docker/tools`: archives and the tools image.

## Rules

- **Commits:** conventional commit messages, no attribution lines.
- **Testing:** Go unit tests, mocked tools, and the integration suite (`make test-integration`), which runs real tools against backends in local Docker containers. Never run commands that could reach real clouds, remote clusters or shared databases; pulling public test images is fine. The one exception, approved by the owner on 2026-12-14: the Google Cloud project `taito-teemu-sandbox`, a sandbox for end-to-end tests. Reach it only through the gcloud directory `~/.config/gcloud-taito-go` (`CLOUDSDK_CONFIG`, and `GOOGLE_APPLICATION_CREDENTIALS` for Terraform), check the project and account before changing anything, label what you create with `taito-e2e`, and remove what a test run leaves behind.
- **Go style:** code must pass `make lint`, including the `wsl_v5` spacing rule and the golines wrapping at 100 columns (a tab counts as 4). Run `make fmt` before committing; it applies both. Where a mechanical wrap reads badly, restructure by hand, for example by moving a long composite literal out of an `if` into a variable.
- **Docs:** the docs describe the Go version as it will be released: write decided behaviour as if it were done, and list what is not true yet under "Docs ahead of the code" in `work/backlog.md`. Providers not verified against the real service carry an Experimental badge. Call this product "Taito Go" ("the Go version" where it is compared with the original), never "Taito CLI". Call the original version "Taito CLI (Bash)" or "the Bash version", never "Taito CLI 1.x". Links meant for its users deliberately point to taito-cli and taitounited.github.io/taito-cli; leave them.
- **Work files:** keep `work/` current, as "Work files" below says.
- **Owner decisions:** ask before publishing anything. Pushing a `v*` tag publishes: it pushes the tools image and creates a release, which is published by itself for a preview once both workflows pass and stays a draft for any other version. `release/check-tag` allows only preview versions (`v1.0.0-preview.N`) until the owner decides that 1.0.0 is ready; do not change it without asking. The docs site deploys on every push to `main` that changes the docs. It is open to search engines since 2026-12-16, when the owner had the repository variable `DOCS_INDEXING` set to `on`; ask before hiding it again.

## Work files

`work/` holds the plan of the owner and Claude. Git ignores it: it is local to this computer and is not described in the docs. A checkout without it has no plan to read; do not recreate it from memory.

- `work/backlog.md`: open work, with the decisions that wait for the owner and "Docs ahead of the code".
- `work/in-progress.md`: what is started and not finished, and what is next.
- `work/completed.md`: what is done and decided, so that it is not raised again.
- `work/ideas.md`: what could be built and nobody has decided to do.

Items are grouped by topic and each has a priority, `[P1]` to `[P3]`, which the top of each file explains. Move an item to `in-progress.md` when you start it and to `completed.md` when it is done, in a line or two; add what you find to `backlog.md`, or to `ideas.md` when nobody has decided to do it. Ask the owner when it is not clear where an item belongs.

## Checks before each commit

Run the ones that cover what you changed.

- **Go:** `gofmt -l .`, `go build ./...`, `make lint`, `go test -race ./...`
- **Full suite:**

  ```sh
  make verify < /dev/null > verify.log 2>&1
  grep -E '^not ok|FAIL|Error' verify.log
  ```

  `verify.log` is ignored by Git.

- **Integration, after changing a command that the suite covers** (the `database`, `environment`, `terraform`, `kubernetes`, `helm`, `secret`, `compose` and `task` commands so far): `make test-integration`. It needs Docker.
- **Preview and packaging:** `bash test/go-preview`; after changing the release scripts or the action, `./test/package` and `./test/github-action`, which package the last commit
- **Docs, in `docs/`:** `npm run build` (it validates links), `npx astro check`, `npm run lint`, `npm run format:check`
- **After changing commands, flags or the config model:** `make docs`. A test (`TestReferenceIsCurrent`) fails when the generated reference is out of date.
