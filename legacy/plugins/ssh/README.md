# ssh plugin

Uses plain ssh with the keys in `~/.ssh`, and `~/.ssh/config.taito` as the
configuration when it exists.

- `taito shell`: Opens a shell in `taito_host_dir` on `taito_host`.
- `taito ssh run ARGS`: Runs ssh with the given arguments.
- `taito db proxy`: Opens the `ssh_db_proxy` tunnel until you press enter.
- Commands that need a database proxy open the `ssh_forward_for_PLUGIN` tunnel
  of the plugins in the command chain when `ssh_db_proxy_enabled` is `true`.
