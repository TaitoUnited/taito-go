// Package bridge connects taito-go to the Bash runtime in legacy/. Everything
// the two sides exchange is listed in this file; change ContractVersion
// whenever a name, argument list or output format below changes.
// The Go tools-image entry point can also call the Bash runner with -q
// autocomplete or -q descriptions to append the compatibility catalogue.
package bridge

// ContractVersion is the version of the Bash↔Go contract. legacy/src/taito
// sets taito_go_contract_version to the same value and refuses a taito-go
// binary that reports another one.
const ContractVersion = "24"

// Hidden subcommands that Bash calls. Unless noted otherwise they write
// newline-separated output and exit non-zero on failure.
const (
	// ContractVersionCommand prints ContractVersion.
	ContractVersionCommand = "__taito_go_contract_version"
	// ResolveCommand prints the command, environment and target of a
	// legacy command address.
	ResolveCommand = "__taito_go_resolve"
	// ProjectDirectoryCommand prints the nearest project directory.
	ProjectDirectoryCommand = "__taito_go_project_dir"
	// ProjectEnvironmentCommand reads DIRECTORY ENVIRONMENT and writes
	// NUL-terminated fields: source ("bash" or "yaml"), zero or more
	// NAME=VALUE assignments, then "ok".
	ProjectEnvironmentCommand = "__taito_go_env"
	// RuntimeCommand runs a compatibility command with the runtime options
	// and arguments given to legacy/src/taito. The caller exports
	// taito_cli_path, taito_checkout_path, taito_src_path, taito_lib_path,
	// taito_util_path, and TAITO_GO_CHAIN_PLANNER. legacy/src/config.bash
	// reads the Bash configuration for it.
	RuntimeCommand = "__taito_go_runtime"
	// ChainNextCommand continues the chain with the current cwd, exported
	// environment, standard streams, and argv. It returns the handler status.
	ChainNextCommand = "__taito_go_chain_next"
	// ProviderCommand runs a provider operation for the Bash helper library
	// (legacy/lib/bash/secret.bash), which legacy extensions still use.
	// Secret SHOW_FILES FILTER and secret-environment PROJECT FILTER print or
	// save the secret values; secret-file DIRECTORY NAME FORMAT saves stdin as
	// a secret file. Generate string [LENGTH], words [COUNT], or uuid writes
	// the generated value followed by a newline.
	ProviderCommand = "__taito_go_provider"
	// HostActionCommand runs one base64-encoded JSON request on the host.
	// Containers queue it as a shell line in the file named by taito_run_fg,
	// and the host runs that file after the container exits.
	HostActionCommand = "__taito_go_host"
)

// bridgeEnvironment lists the variables that only exist for the bridge,
// with the side that sets them. Plugin settings (taito_*, database_*) are
// read from the configuration Bash already exports and are not listed
// here. contract_test.go checks that the list is complete.
var bridgeEnvironment = map[string]string{
	"TAITO_GO_CHAIN_PLANNER":         "Go: path of the taito-go binary that plans plugin chains",
	"TAITO_GO_CALL_CHAIN":            "Go: newline-separated plugin call chain",
	"TAITO_GO_EXTENSION_NOTICE":      "Go: set once the legacy extension notice is shown",
	"TAITO_GO_CONTAINER_RUNNER":      "user: run Bash commands with this container launcher",
	"TAITO_GO_DATABASE_PROXY_ACTIVE": "Go: set to true while a database proxy serves the command",
	"TAITO_GO_KUBE_CONTEXT":          "Go: kubectl context of taito.yaml for the kubectl steps",
	"TAITO_GO_KUBE_NAMESPACE":        "Go: kubectl namespace of taito.yaml for the kubectl steps",
	"taito_go_runtime_path":          "Bash: path of taito-go inside the container",
	"taito_go_host_executable":       "Go: path of taito-go on the host, for queued host requests",
	"taito_go_contract_version":      "Bash: contract version that legacy/src/taito expects",
	"taito_go_command":               "Go: the command that runs Taito CLI on the host, for messages and host scripts; taito when unset",
}
