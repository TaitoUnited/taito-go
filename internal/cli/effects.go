package cli

import (
	"cmp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/docgen"
)

// annotationEffect holds the effect of a command.
const annotationEffect = docgen.AnnotationEffect

// An effect tells what running a command changes. With --plan every
// command only reads.
const (
	// effectRead changes nothing.
	effectRead = "read"
	// effectLocal changes only this computer, whatever --env is: it writes
	// files, builds images or signs in.
	effectLocal = "local"
	// effectChange changes the environment that the command runs for: the
	// containers and databases of this computer without --env, and a
	// remote environment with it.
	effectChange = "change"
	// effectDestructive removes data or resources of that environment.
	effectDestructive = "destructive"
	// effectSecrets prints or writes secret values.
	effectSecrets = "secrets"
)

// effectDescriptions explain the effects, in the order of their weight.
var effectDescriptions = []struct{ Name, Description string }{
	{effectRead, "Changes nothing. Every command with --plan is read."},
	{effectLocal, "Changes only this computer, whatever --env is: files, images, sign-ins."},
	{effectChange, "Changes the environment that it runs for: this computer without --env, " +
		"and a remote environment with --env."},
	{effectDestructive, "Removes data or resources of the environment that it runs for."},
	{effectSecrets, "Prints or writes secret values."},
}

// effects is the effect of every command that runs something, by its
// words. A test fails for a command without an entry.
var effects = map[string]string{
	"compose start":        effectChange,
	"compose restart":      effectChange,
	"compose stop":         effectChange,
	"compose status":       effectRead,
	"compose recreate":     effectDestructive,
	"compose exec":         effectChange,
	"compose run":          effectChange,
	"compose shell":        effectChange,
	"compose logs":         effectRead,
	"compose copy-to":      effectChange,
	"compose copy-from":    effectLocal,
	"compose config":       effectRead,
	"compose down":         effectDestructive,
	"compose copy-secrets": effectChange,
	"compose suggest":      effectLocal,
	"compose list":         effectRead,
	"compose prune":        effectDestructive,

	"database connect":        effectChange,
	"database status":         effectRead,
	"database dump":           effectLocal,
	"database import":         effectDestructive,
	"database restore":        effectDestructive,
	"database create":         effectChange,
	"database drop":           effectDestructive,
	"database recreate":       effectDestructive,
	"database kill":           effectChange,
	"database users":          effectChange,
	"database migrate add":    effectLocal,
	"database migrate deploy": effectChange,
	"database migrate revert": effectDestructive,
	"database migrate rebase": effectDestructive,
	"database migrate log":    effectRead,
	"database migrate status": effectRead,
	"database migrate verify": effectRead,
	"database proxy":          effectRead,

	// The effect of a task is the one that it declares, or change.
	"task list": effectRead,
	"task run":  effectChange,

	"links": effectRead,
	"open":  effectRead,
	"wait":  effectRead,

	"kubernetes status":    effectRead,
	"kubernetes exec":      effectChange,
	"kubernetes shell":     effectChange,
	"kubernetes restart":   effectChange,
	"kubernetes logs":      effectRead,
	"kubernetes copy-to":   effectChange,
	"kubernetes copy-from": effectLocal,
	"kubernetes forward":   effectRead,
	"kubernetes show":      effectRead,
	"kubernetes edit":      effectChange,
	"kubernetes scale":     effectChange,
	"kubernetes wait":      effectRead,

	"cloud-run status":  effectRead,
	"cloud-run restart": effectChange,
	"cloud-run execute": effectChange,
	"cloud-run logs":    effectRead,
	"cloud-run shell":   effectChange,

	"deploy":              effectChange,
	"environment apply":   effectChange,
	"environment down":    effectDestructive,
	"environment destroy": effectDestructive,
	"environment init":    effectChange,
	"environment output":  effectRead,
	"environment info":    effectRead,
	"environment list":    effectRead,
	"auth":                effectLocal,
	"promote":             effectChange,

	"image bake":    effectLocal,
	"image exists":  effectRead,
	"image promote": effectChange,
	"image load":    effectLocal,

	"helm history":  effectRead,
	"helm rollback": effectChange,
	"helm upgrade":  effectChange,

	"terraform module plan":  effectRead,
	"terraform module apply": effectChange,

	"pulumi stack preview": effectRead,
	"pulumi stack output":  effectRead,
	"pulumi stack up":      effectChange,
	"pulumi stack destroy": effectDestructive,

	"secret read":     effectSecrets,
	"secret add":      effectChange,
	"secret write":    effectChange,
	"secret generate": effectChange,
	"secret remove":   effectDestructive,
	"secret export":   effectSecrets,

	"zone apply":   effectChange,
	"zone destroy": effectDestructive,
	"zone init":    effectChange,
	"zone status":  effectRead,
	"zone doctor":  effectRead,

	"config validate": effectRead,
	"config explain":  effectRead,
	"config print":    effectRead,
	"config migrate":  effectLocal,
	"doctor":          effectRead,
	"commands":        effectRead,
	"agent check":     effectRead,
	"agent init":      effectLocal,
	"approve":         effectLocal,

	"extension fetch":   effectLocal,
	"extension migrate": effectLocal,
	// A plugin step does what its manifest says.
	"extension run": effectChange,

	"ext title":        effectRead,
	"ext note":         effectRead,
	"ext confirm":      effectRead,
	"ext open":         effectRead,
	"ext secret get":   effectSecrets,
	"ext secret set":   effectChange,
	"ext database env": effectSecrets,

	"random string": effectRead,
	"random words":  effectRead,
	"random uuid":   effectRead,
	"version":       effectRead,
	"upgrade":       effectLocal,

	"docs reference": effectLocal,
	"docs schema":    effectLocal,
}

// commandWords are the words of cmd after the name of the program.
func commandWords(cmd *cobra.Command) string {
	return strings.TrimPrefix(strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()), " ")
}

// markEffects gives every command that has no actions its effect. A
// command that is not in effects, such as one of a plugin, counts as a
// change.
func markEffects(root *cobra.Command) {
	for _, cmd := range leafCommands(root) {
		if cmd.Annotations == nil {
			cmd.Annotations = map[string]string{}
		}

		cmd.Annotations[annotationEffect] = cmp.Or(effects[commandWords(cmd)], effectChange)
	}
}

// leafCommands are the commands below root that have no actions, in the
// order of the help.
func leafCommands(root *cobra.Command) []*cobra.Command {
	var leaves []*cobra.Command

	for _, cmd := range root.Commands() {
		switch {
		case cmd.Name() == "help" || cmd.Name() == "completion" || strings.HasPrefix(cmd.Name(), "__"):
		case cmd.HasSubCommands():
			leaves = append(leaves, leafCommands(cmd)...)
		default:
			leaves = append(leaves, cmd)
		}
	}

	return leaves
}
