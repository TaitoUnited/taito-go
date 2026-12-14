package bridge

import "strings"

// Commands were retired in two ways. A retired command fails before the
// configuration is read, with a message on stderr. A removed command
// fails with status 130 after the configuration is read, like the Bash
// dispatcher did, with a note on stdout.

// retiredCommand returns the message that explains what replaces a retired
// command, or "" for other commands.
func retiredCommand(command string) string {
	switch {
	case strings.HasPrefix(command, "curl-"):
		return "Fetching links with curl was retired. Run '" + commandName() + " link NAME' and pass the URL to curl."
	case command == "storage-ls" || strings.HasPrefix(command, "storage-copy-") || strings.HasPrefix(command, "storage-sync-"):
		return "Storage listing, copy and sync were never implemented and were retired. Use the provider tool, for example 'gcloud storage ls|cp|rsync gs://BUCKET'."
	case command == "feat" || strings.HasPrefix(command, "feat-"):
		return "The feat branch workflow was retired. Run git directly, for example 'git switch -c feat/NAME' and 'git rebase -i origin/dev'."
	}

	switch command {
	case "workspace-clean", "workspace-kill":
		return "Machine-wide Docker cleanup was removed. Use " + commandName() + " stop to stop the current project or docker system df to inspect disk use."
	case "util-commit":
		return "Changing the running Taito image was removed. Build a custom image and set taito_image in your project configuration."
	case "build-publish":
		return "The build publish placeholder was removed. Use artifact prepare and artifact release to build and promote artifacts."
	case "deployment-build":
		return "The deployment build placeholder was removed. Use deployment deploy with a prebuilt version."
	case "project-create", "project-create-continue", "project-migrate", "project-migrate-continue",
		"project-upgrade", "project-upgrade-continue", "project-settings":
		return "Project templates were retired. Clone the template repository and configure the project by hand."
	case "helm2-convert", "helm2-dangerous-cleanup-everything", "helm2-down":
		return "Helm 2 support was retired. Helm 2 reached end of life in 2020. Use Helm 3 and '" + commandName() + " env destroy' or '" + commandName() + " down'."
	case "util-random-string", "util-random-words", "util-random-uuid":
		return "The util random aliases were retired. Run '" + commandName() + " random string', 'random words' or 'random uuid'."
	case "util-browser":
		return "util browser was retired. Configure a link and run '" + commandName() + " open NAME'."
	case "pull",
		"push",
		"stage",
		"unstage",
		"commit",
		"commit-revert",
		"commit-undo",
		"commit-erase",
		"commit-empty",
		"tag",
		"untag":
		equivalent := map[string]string{"stage": "add .", "unstage": "reset"}[command]

		if equivalent == "" {
			equivalent, _, _ = strings.Cut(command, "-")
		}

		return "The Git wrapper commands were retired. Run git directly, for example 'git " + equivalent + "'."
	case "discard":
		return "discard was retired. Run 'git restore .' to revert tracked files, and 'git clean -df' to delete untracked files."
	case "template-create":
		return "Opening the conventions page after template creation was retired. Run '" + commandName() + " open conventions'."
	case "project-generate":
		return "Generating README.md links was retired. Run '" + commandName() + " -h' to list the project links."
	case "db-copyquick-between":
		return "Database quick copy was removed. Use db copy between:SOURCE_ENV:DEST_ENV or db dump and db import."
	}

	return ""
}

// removedCommands are the commands that the Bash dispatcher already
// rejected, with the lines it printed.
func removedCommands() map[string][]string {
	return map[string][]string{
		"kaboom": {
			"",
			"'" + commandName() + " kaboom' has been removed. Run '" + commandName() + " develop' instead.",
		},
		"project-docs": {"", "'" + commandName() + " project docs' has been removed."},
		"__upgrade": {
			"",
			"NOTE: '" + commandName() + " --upgrade' is no longer. Run '" + commandName() + " upgrade'.",
		},
		"__auth": {
			"",
			"NOTE: '" + commandName() + " --auth' is no longer. Run '" + commandName() + " auth:ENV'.",
		},
		"secrets": {
			"",
			"NOTE: '" + commandName() + " secrets' is no longer. Run '" + commandName() + " secret show:ENV'.",
		},
		"env-rotate": {
			"",
			"NOTE: 'env rotate' is no longer. Run '" + commandName() + " secret rotate:ENV'.",
		},
	}
}

// removedCommand returns the lines that explain a removed command.
func removedCommand(command string) ([]string, bool) {
	if strings.HasPrefix(command, "vc-") {
		return []string{
			"",
			"NOTE: '" + commandName() + " vc' commands have been removed. See help:",
			"$ " + commandName() + " env -h",
		}, true
	}

	lines, ok := removedCommands()[command]

	return lines, ok
}
