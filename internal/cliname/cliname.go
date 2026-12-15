// Package cliname holds the name that Taito CLI is run as on the command
// line. Help, usage lines, examples, messages and the generated reference
// use it, so that one constant decides the name.
//
// The Go version is taito-go while Taito CLI (Bash) is still in use, so that
// both can be installed on one machine and in one PATH: the Bash version stays taito.
// When the Bash version is retired, Command becomes taito.
package cliname

// Command is the command that runs Taito CLI.
const Command = "taito-go"
