# Security policy

## Report a vulnerability

Report a vulnerability privately, not in a public issue: open the [Security tab](https://github.com/TaitoUnited/taito-go/security/advisories/new) of this repository and choose "Report a vulnerability". Only the maintainers see the report.

Include what you can of:

- the version (`taito-go --version`) and the operating system
- the command or configuration that shows the problem
- what an attacker could do with it

We answer within five working days, and tell you whether we can reproduce the problem and what we plan to do. Please give us time to release a fix before you publish details.

## What counts

Taito CLI runs other tools with your credentials: Docker, Terraform, Helm, kubectl, database clients and the command-line tools of cloud providers. Problems we want to hear about include:

- a secret value that Taito prints, logs, passes as a command-line argument or writes to a file that others can read
- a `taito.yaml`, plugin manifest or project file that makes Taito run a command its author did not intend
- a command without `--env` that reaches a remote environment
- a release archive, the `taito-tools` image or the GitHub Action containing or fetching something it should not
- a way for a pull request from a fork to run code with the permissions of this repository's workflows

A project's own `taito.yaml`, tasks and plugins run commands by design: a project that you run Taito in is trusted like its `Makefile` or `package.json` scripts.

## Supported versions

Taito CLI is in preview. Fixes go to the `main` branch and the next release; earlier previews get no updates.

The Bash version of Taito CLI lives in [TaitoUnited/taito-cli](https://github.com/TaitoUnited/taito-cli); report its problems there.
