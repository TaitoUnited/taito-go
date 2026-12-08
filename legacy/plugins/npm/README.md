# npm plugin

Runs `package.json` scripts as Taito CLI commands, and installs libraries on
`taito install` and `taito env apply` of the local environment.

A script named after a command runs before the rest of the command, for
example `info:prod` for `taito info:prod`. A `taito-COMMAND` script replaces
the command, and a `taito-host-COMMAND` script replaces it and runs on the
host. Leading `--options` become part of the script name:
`taito test:server:dev --watch suite` runs `test:server:dev:watch -- suite`.

`taito install` runs `npm install` (`npm ci` with `--lock`) on the host, then
the `install-ci` script in CI/CD, or the `install-dev` script locally after a
confirmation. `--all` runs `install-all` instead, and `--clean` first runs
`install-clean` and deletes every `node_modules` directory.

## Configuration

- **taito_npm_use_yarn**: Use yarn instead of npm. Value: `true` or `false`. Default: `false`.
