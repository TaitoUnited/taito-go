# LINKS

`taito open NAME[:ENV]` opens a link configured in `link_urls` or `link_global_urls` in the browser, and `taito link NAME[:ENV]` prints it. Each entry has the form `* NAME[:ENV][#LABEL]=URL Description`.

The handler runs in Go (`internal/bridge/native_links.go`); this directory only documents the plugin. Projects that use `taito.yaml` define links under `links` and use `taito-go open` and `taito-go links`.
