package project

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/shortform"
)

// The workflows of GitHub Actions of the Bash version ran the taito
// command in two ways: a run step with the image of the Bash version as the
// container of the job, whose lines the migration rewrites like those of a
// script, and a step that ran the image itself with the command as its
// arguments:
//
//	- name: Deploy
//	  uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp
//	  with:
//	    args: deployment deploy:${{ env.ENV }} ${{ env.IMAGE_TAG }}
//
// The tools image of the Go version has no entry point, so such a step
// becomes a run step that calls taito-go on the runner, with the command
// converted as on a line of a script, and the job gets the setup step of
// the GitHub Action before the first one. A step that the migration cannot
// convert keeps the image of the Bash version and goes on the checklist.

// dockerStep matches the uses line of a step that runs the image of the
// Bash version: the indentation, the "- " of a step that starts with it,
// and the tag of the image.
var dockerStep = regexp.MustCompile(
	`^(\s*)(- )?uses:\s*["']?docker://(?:ghcr\.io/)?taitounited/taito-cli:([A-Za-z0-9._-]+)["']?\s*$`,
)

// yamlKey matches a key of a mapping on a line: the indentation, the
// "- " of a list item and the key.
var yamlKey = regexp.MustCompile(`^(\s*)(- )?([A-Za-z0-9_-]+):(?:\s|$)`)

// actionStep matches the step that installs the Go version.
var actionStep = regexp.MustCompile(`(?i)\buses:\s*["']?TaitoUnited/taito-go@`)

// workflowStep is a docker step of a workflow: the lines of the step, by
// index, and what the migration does with them.
type workflowStep struct {
	// first is the index of the first line of the step, the one with the
	// "- ", and uses the index of its uses line.
	first, uses int
	// end is the index after the last line of the step.
	end int
	// dash is the indentation of the "- " of the step.
	dash string
	// tag is the tag of the image of the Bash version.
	tag string
	// args is the command line of the step, and argLines the indices of
	// the lines of with and args, which the migration removes.
	args     string
	argLines []int
	// problem is why the step cannot be converted.
	problem string
}

// indentOf returns the indentation of a line, counting "- " of a list item
// as part of it.
func indentOf(line string) int {
	match := yamlKey.FindStringSubmatch(line)

	if match == nil {
		return len(line) - len(strings.TrimLeft(line, " "))
	}

	return len(match[1]) + len(match[2])
}

// blank tells whether a line of YAML holds no key: empty or a comment.
func blank(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || strings.HasPrefix(trimmed, "#")
}

// dockerSteps finds the docker steps of a workflow and reads their
// arguments.
func dockerSteps(lines []string) []workflowStep {
	var steps []workflowStep

	for index, line := range lines {
		match := dockerStep.FindStringSubmatch(strings.TrimRight(line, "\r\n"))

		if match == nil {
			continue
		}

		step := workflowStep{uses: index, first: index, tag: match[3]}
		keys := len(match[1]) + len(match[2])

		if match[2] != "" {
			step.dash = match[1]
		} else {
			// The "- " of the step is on an earlier line of the step.
			for previous := index - 1; previous >= 0; previous-- {
				if blank(lines[previous]) {
					continue
				}

				found := yamlKey.FindStringSubmatch(lines[previous])

				if found == nil || indentOf(lines[previous]) != keys {
					break
				}

				if found[2] != "" {
					step.first, step.dash = previous, found[1]
					break
				}
			}

			if step.first == index {
				step.problem = "the migration cannot read the step"
			}
		}

		step.end = len(lines)

		for next := index + 1; next < len(lines); next++ {
			if blank(lines[next]) {
				continue
			}

			if indentOf(lines[next]) < keys || strings.HasPrefix(
				strings.TrimSpace(lines[next]), "- ",
			) && indentOf(lines[next]) <= keys {
				step.end = next
				break
			}
		}

		if step.problem == "" {
			step.readArgs(lines, keys)
		}

		steps = append(steps, step)
	}

	return steps
}

// readArgs reads with.args of a step whose keys are at the indentation
// keys, and the problem when the step has other inputs.
func (step *workflowStep) readArgs(lines []string, keys int) {
	with := -1

	for index := step.first; index < step.end; index++ {
		match := yamlKey.FindStringSubmatch(lines[index])

		if match != nil && indentOf(lines[index]) == keys && match[3] == "with" {
			with = index
		}
	}

	if with < 0 {
		step.problem = "the step has no with.args, so the migration cannot tell the command"
		return
	}

	step.argLines = append(step.argLines, with)
	inputs := -1
	parts := []string{}

	for index := with + 1; index < step.end; index++ {
		line := strings.TrimRight(lines[index], "\r\n")

		if blank(line) {
			if strings.TrimSpace(line) == "" && len(parts) > 0 {
				step.argLines = append(step.argLines, index)
			}

			continue
		}

		indent := indentOf(line)

		if indent <= keys {
			break
		}

		match := yamlKey.FindStringSubmatch(line)

		if inputs < 0 && match != nil {
			inputs = indent
		}

		switch {
		case indent == inputs && match != nil && match[3] == "args":
			value := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "args:"))

			if !strings.HasPrefix(value, ">") && !strings.HasPrefix(value, "|") {
				parts = append(parts, unquote(value))
			}
		case indent == inputs && match != nil:
			step.problem = "the step sets with." + match[3] + ", which the image of the Bash " +
				"version read, so the migration cannot convert it"

			return
		case indent > inputs && inputs >= 0:
			// A line of a block scalar of args.
			parts = append(parts, strings.TrimSpace(line))
		}

		step.argLines = append(step.argLines, index)
	}

	// The blank lines at the end of with belong to the next step.
	for len(step.argLines) > 0 && strings.TrimSpace(lines[step.argLines[len(step.argLines)-1]]) == "" {
		step.argLines = step.argLines[:len(step.argLines)-1]
	}

	step.args = strings.Join(parts, " ")

	if step.args == "" {
		step.problem = "the step has no with.args, so the migration cannot tell the command"
	}
}

// plainScalar tells whether text can be written as a plain scalar of
// YAML after a key.
func plainScalar(text string) bool {
	return text != "" && !strings.ContainsAny(text[:1], `'"[]{}&*!|>%@,#?:-`) &&
		!strings.Contains(text, ": ") && !strings.Contains(text, " #") &&
		!strings.HasSuffix(text, ":")
}

// workflowEdits converts the docker steps of a workflow to run steps and
// returns the edits of their lines, by the index of the line. Each job
// gets the setup step of the GitHub Action before its first converted
// step, unless it has one.
func (m *migrator) workflowEdits(file string, lines []string) map[int]FileEdit {
	edits := map[int]FileEdit{}
	setUp := map[int]bool{}

	// The steps that keep the image, and what to write for each kind.
	var uses []Use

	var advice []string

	defer func() {
		if len(uses) == 0 {
			return
		}

		m.checklist.add(ChecklistItem{
			ID:    "ci-docker-steps:" + file,
			Kind:  ItemEdit,
			Title: "Convert the steps of " + file + " that run the image of the Bash version",
			Uses:  uses,
			Why: "these steps run the image of the Bash version with the command as their " +
				"arguments (uses: docker://…, with: args:), and the migration cannot convert " +
				"them. The tools image of the Go version has no entry point, so the migration " +
				"leaves the image of the Bash version in them",
			Do: "Replace each step with a run step after the setup step of the GitHub Action " +
				"(uses: TaitoUnited/taito-go@v" + m.toolsVersion + "), and check the command with " +
				"--plan. By the command of the step: " + strings.Join(advice, "; ") + ". The item " +
				"goes when no step of the file runs the image.",
			Guide: guideCI,
		})
	}()

	for _, step := range dockerSteps(lines) {
		if step.problem == "" {
			step.problem = m.stepCommand(file, &step)
		}

		if step.problem != "" {
			text := strings.TrimSpace(lines[step.uses])

			if step.args != "" {
				text = "args: " + step.args
			}

			kind := m.stepKind(step)
			uses = append(uses, Use{File: file, Line: step.uses + 1, Text: text})

			if !slices.ContainsFunc(advice, func(line string) bool {
				return strings.HasPrefix(line, kind+":")
			}) {
				advice = append(advice, kind+": "+m.stepAdvice(kind, step.problem))
			}

			// The image stays, so that the line is not converted either.
			edits[step.uses] = FileEdit{
				File: file,
				Line: step.uses + 1,
				Old:  lines[step.uses],
				New:  lines[step.uses],
			}

			continue
		}

		m.ciCalls = append(m.ciCalls, Use{File: file, Line: step.uses + 1, Text: step.args})

		keys := strings.Repeat(" ", indentOf(lines[step.uses]))
		run := keys + "run: " + step.args

		if !plainScalar(step.args) {
			run = keys + "run: >-\n" + keys + "  " + step.args
		}

		if strings.HasPrefix(strings.TrimSpace(lines[step.uses]), "- ") {
			run = step.dash + "- run: " + strings.TrimPrefix(run, keys+"run: ")
		}

		edits[step.uses] = FileEdit{
			File: file,
			Line: step.uses + 1,
			Old:  lines[step.uses],
			New:  run,
		}

		for _, index := range step.argLines {
			edits[index] = FileEdit{File: file, Line: index + 1, Old: lines[index], Delete: true}
		}

		job := m.jobOf(lines, step.first)

		if setUp[job] || m.hasAction(lines, job, step.first) {
			continue
		}

		setUp[job] = true
		setup := strings.Join([]string{
			step.dash + "- uses: TaitoUnited/taito-go@v" + m.toolsVersion,
			step.dash + "  with:",
			step.dash + "    tools: container",
			step.dash + "    tools-image: " + m.toolsImage(step.tag),
		}, "\n")

		// The steps of the job are apart, so the new one is too.
		if step.first > 0 && strings.TrimSpace(lines[step.first-1]) == "" {
			setup += "\n"
		}

		if edit, found := edits[step.first]; found {
			edit.New = setup + "\n" + edit.New
			edits[step.first] = edit
		} else {
			edits[step.first] = FileEdit{
				File: file, Line: step.first + 1, Old: lines[step.first],
				New: setup + "\n" + lines[step.first],
			}
		}
	}

	return edits
}

// artifactCommand is the second word of an artifact command of the Bash
// version.
var artifactCommand = regexp.MustCompile(`^\s*artifact\s+([a-z]+)`)

// stepKind names what a step that the migration cannot convert runs: the
// command words of the Bash version, such as artifact-prepare, or the
// reason for a step whose command it cannot read.
func (m *migrator) stepKind(step workflowStep) string {
	if step.args == "" {
		return "other inputs"
	}

	found := m.calls("taito " + step.args)

	if len(found) != 1 || len(found[0].words) == 0 {
		return "other commands"
	}

	key := shortform.Key(found[0].words)

	// The Go version has no artifact command, so the migration reads only
	// its first word.
	if key == "artifact" {
		if match := artifactCommand.FindStringSubmatch(step.args); match != nil {
			key += "-" + match[1]
		}
	}

	if (key == "deploy" || key == "deployment-deploy") && strings.Contains(step.args, "${{") &&
		strings.Contains(step.args, "labels") {
		return key + " with labels"
	}

	return key
}

// stepAdvice is what to write in place of a step of a kind, by
// stepKind, with the reason of the migration when it has nothing better.
func (m *migrator) stepAdvice(kind, problem string) string {
	command := cliname.Command

	switch kind {
	case "artifact-prepare":
		return "build the image with 'run: " + command + " image bake --env ENV --image-tag TAG " +
			"--push TARGET', with images.TARGET in taito.yaml and its Bake target (see the " +
			"images item), as " + guideGitHubBake + " shows; a context or Dockerfile other than " +
			"TARGET/Dockerfile.build goes to the Bake target"
	case "artifact-release":
		return "copy the tested image to its final tag with 'run: " + command + " image promote " +
			"--env ENV --image-tag TAG TARGET', with ${image.tag} in its promote section, as " + guidePromote + " shows"
	case "deployment-wait":
		return "set wait: true on the Helm release in deployments.helm, so that the deployment " +
			"waits, and remove the step, or run '" + command + " kubernetes wait --env ENV TARGET' " +
			"for each target once kubernetes.targets has its selectors; '" + command +
			" wait --env ENV LINK' waits until a link of the project answers"
	case "deploy with labels", "deployment-deploy with labels":
		return "render the values file of each label of the pull request with --render, with the " +
			"loop of " + guidePullRequestLabels
	case "env-merge":
		return "merge the branch with git in a run step, such as 'git merge --ff-only " +
			"origin/SOURCE && git push origin HEAD:TARGET', with a token that may push"
	case "other inputs":
		return problem + "; run the command of the step in a run step"
	}

	return problem
}

// stepCommand converts the arguments of a docker step to the command line
// of the Go version, as a line of a script that runs taito would be, or
// tells why it cannot.
func (m *migrator) stepCommand(file string, step *workflowStep) string {
	line := "taito " + step.args
	found := m.calls(line)

	switch {
	case len(found) != 1 || found[0].start != 0:
		return "the migration cannot read the command " + step.args
	case found[0].problem != "":
		return found[0].problem
	}

	converted := m.rewriteCalls(file, step.uses+1, line)
	m.checkConfirmations(file, step.uses+1, converted)
	step.args = converted

	return ""
}

// jobOf returns the index of the steps line of the job of the step that
// starts at index first, or -1.
func (m *migrator) jobOf(lines []string, first int) int {
	indent := indentOf(lines[first]) - 2

	for index := first - 1; index >= 0; index-- {
		match := yamlKey.FindStringSubmatch(lines[index])

		if match != nil && match[3] == "steps" && len(match[1]) < indent+2 {
			return index
		}
	}

	return -1
}

// hasAction tells whether the job whose steps start after the line at
// index job runs the setup step of the GitHub Action before the line at
// index before.
func (m *migrator) hasAction(lines []string, job, before int) bool {
	for index := job + 1; index < before && index >= 0; index++ {
		if actionStep.MatchString(lines[index]) {
			return true
		}
	}

	return false
}

// String describes a step for a test.
func (step workflowStep) String() string {
	return fmt.Sprintf("%d-%d uses %d args %q lines %v problem %q",
		step.first, step.end, step.uses, step.args, step.argLines, step.problem)
}
