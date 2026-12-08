# Basic plugin

The basic plugin is enabled for every project. Its handlers and hooks are
implemented in Go (`internal/bridge/native.go` and `native_help.go`) and run
as steps of the plugin chain. An extension can still replace the plugin with
its own `basic` directory.
