package bridge

import (
	"cmp"
	"os"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/git"
	"github.com/TaitoUnited/taito-go/internal/process"
)

// The steps of the git-global plugin. Environment branches are named after
// the environments, except that prod is master.

// echoLines is a shell script that prints lines.
func echoLines(lines ...string) string {
	var script strings.Builder

	for _, line := range lines {
		if line == "" {
			script.WriteString("  echo\n")
		} else {
			script.WriteString("  echo " + process.Quote(line) + "\n")
		}
	}

	return script.String()
}

// printGitConventions prints the branch conventions inside a Git work tree.
func (step nativeStep) printGitConventions() error {
	return step.onHost("\nif git rev-parse --is-inside-work-tree > /dev/null; then\n" + echoLines(
		"Version control conventions", "",
		"Environment branches:",
		"- Branch naming: demo, dev, test, uat, stag, canary, master.",
		"- Environment branches should be merged to one another in the following",
		"  order: demo -> dev -> test -> uat/qa -> stag -> canary -> master.",
		"- Environment branches should be merged using fast-forward only.",
		"- dev is the only environment branch that you should commit changes to.", "",
		"Feature branches:",
		"- Naming with feat/ prefix, for example: feat/delete-user.",
		"- Feature branches are created from dev branch and merged back to it",
		"  using non-fast-forward to keep a clear feature branch history.",
		"- You should rebase your feature branch with the dev branch before",
		"  merge. It is recommended to squash some of your commits during rebase",
		"  to keep a clean version history.",
		"- You should delete a feature branch once it is no longer needed.", "",
		"Hotfix branches:",
		"- TODO", "",
	) + "fi\n")
}

func (step nativeStep) listEnvironmentBranches() error {
	branches := strings.Fields(step.getenv("taito_environments"))

	for index, env := range branches {
		branches[index] = branchOf(env)
	}

	step.println(strings.Join(branches, " "))

	return nil
}

// switchEnvironmentBranch switches to the branch of the environment,
// creating it from the source branch (dev by default) after confirmation.
func (step nativeStep) switchEnvironmentBranch() error {
	if err := step.require("taito_branch"); err != nil {
		return err
	}

	branch := git.Branch{
		Source:      branchOf(cmp.Or(step.first(), "dev")),
		Destination: step.getenv("taito_branch"),
		Environment: true,
	}

	switch {
	case step.ci():
		return git.Repository{
			Runner:  step.runner,
			Streams: step.interactiveStreams(),
		}.Checkout(
			step.ctx,
			branch,
		)
	case step.getenv("taito_go_host_executable") != "" && step.getenv("taito_run_fg") != "":
		return queueHostAction(step.getenv, branchAction{Kind: "git-branch", Branch: branch})
	}

	quote, source, dest := process.Quote, branch.Source, branch.Destination

	return step.onHost(`
set -e
if git rev-parse --is-inside-work-tree > /dev/null && \
   ! git checkout ` + quote(dest) + ` 2> /dev/null
then
  read -t 1 -n 1000 discard || :
  read -p ` + quote("Creating a new branch "+dest+" from "+source+". Do you want to continue? [Y/n] ") + ` -n 1 -r confirm
  echo
  if ! [[ ${confirm} =~ ^[Yy]*$ ]]; then
    echo Cancelled
    exit 130
  fi
  git checkout ` + quote(source) + `
  git pull
  git checkout -b ` + quote(dest) + `
  git push --no-verify -u origin ` + quote(dest) + `
else
  git branch --set-upstream-to=` + quote("origin/"+dest) + ` ` + quote(dest) + `
fi
`)
}

// mergeEnvironmentBranches fast-forwards the environment branches from the
// merge source up to the merge destination, along taito_env_merges.
func (step nativeStep) mergeEnvironmentBranches() error {
	if err := step.require(
		"taito_env_merge_source",
		"taito_env_merge_dest",
		"taito_env_merges",
	); err != nil {
		return err
	}

	push := []string{"git", "push", "--no-verify"}

	if step.hasArg("--force") {
		push = append(push, "--force-with-lease")
	}

	source, dest := step.getenv("taito_env_merge_source"), step.getenv("taito_env_merge_dest")
	found := false

	for _, merge := range strings.Fields(step.getenv("taito_env_merges")) {
		if found = found || strings.HasPrefix(merge, source+"->"); found {
			from, _ := beforeLast(merge, "->")

			if err := step.mergeEnvironmentBranch(from, afterLast(merge, "->"), push); err != nil {
				return err
			}
		}

		if strings.HasSuffix(merge, "->"+dest) {
			break
		}
	}

	step.println("")

	return nil
}

func (step nativeStep) mergeEnvironmentBranch(source, dest string, push []string) error {
	if dest == "master" && !strings.HasSuffix(step.getenv("taito_project"), "-template") &&
		unconfigured() {
		step.println("",
			"--------------------------------------------------------",
			"WARNING: This project has not yet been fully configured.",
			"See the '[ ] All done' checkboxes in CONFIGURATION.md.",
			"--------------------------------------------------------")
	}

	script := "\n  echo -e " + process.Quote(
		step.getenv("H2s")+"Merging "+source+" -> "+dest+step.getenv("H2e"),
	) + "\n"

	if !step.ci() {
		script += `  (read -t 1 -n 1000 discard || :)
  read -p "Do you want to continue? [Y/n] " -n 1 -r confirm
  echo
  if ! [[ ${confirm:-y} =~ ^[Yy]*$ ]]; then
    echo
    exit 130
  fi
`
	}

	script += echoLines("Merging...") +
		"  git fetch origin " + process.Quote(source+":"+dest) + "\n" +
		"  " + process.QuoteArgs(append(push, "origin", dest)) + "\n" + echoLines("")

	if step.getenv("taito_ci_provider") == "local" {
		line := strings.Repeat("-", 70)
		script += echoLines(
			line,
			"TIP: Run '"+commandName()+" ci run:"+strings.Replace(
				dest,
				"master",
				"prod",
				1,
			)+"' to execute CI/CD locally.",
			line,
			"",
		)
	}

	return step.onHost(script)
}

// unconfigured reports whether CONFIGURATION.md has an unchecked
// "All done" box.
func unconfigured() bool {
	data, err := os.ReadFile("CONFIGURATION.md")
	return err == nil && strings.Contains(string(data), "* [ ] All done")
}
