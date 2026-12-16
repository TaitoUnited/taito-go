package project

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// PromoteFastForward is the promotion method that moves the branch of the
// environment forward to the commit of the other branch, without a merge
// commit.
const PromoteFastForward = "fast-forward"

// PromoteRemote is the Git remote of a promotion that names none.
const PromoteRemote = "origin"

// Promote configures `taito-go promote`, which moves the branch of the
// environment to the commit of the branch of another environment.
type Promote struct {
	// From is the environment whose branch is promoted, such as `dev`. It
	// needs a `branch` of its own.
	From string `yaml:"from" json:"from" schema:"required,pattern=name"`
	// Method is how the branch moves. With `fast-forward` the branch must
	// be an ancestor of the branch that is promoted, and it moves to that
	// commit without a merge commit.
	Method string `yaml:"method" json:"method,omitempty" schema:"enum=fast-forward" default:"fast-forward"`
	// Remote is the Git remote that has both branches.
	Remote string `yaml:"remote" json:"remote,omitempty" schema:"pattern=name" default:"origin"`
	// Watch follows the pipeline of the branch after the promotion and
	// fails when it fails. It needs `requires.githubActions`.
	Watch bool `yaml:"watch" json:"watch,omitempty"`
	// Link is the name of a link of `links` to show in the summary and
	// after the promotion, such as the address of the application in the
	// environment.
	Link string `yaml:"link" json:"link,omitempty" schema:"pattern=name"`
	// Checks are questions that a person answers before the promotion when
	// the files that they name changed.
	Checks []PromoteCheck `yaml:"checks" json:"checks,omitempty"`
	// Requires is what a CI/CD service must tell before the promotion.
	Requires *PromoteRequires `yaml:"requires" json:"requires,omitempty"`
}

// PromoteCheck is a question about a kind of change, such as a database
// migration.
type PromoteCheck struct {
	// Name is shown in the summary of the promotion.
	Name string `yaml:"name" json:"name" schema:"required"`
	// Paths are the files of the check, relative to the root of the
	// repository, with `/` between directories: `*` stands for a part of
	// a name, `**` for any number of directories, and a path that ends in
	// `/` for everything under a directory.
	Paths []string `yaml:"paths" json:"paths" schema:"required,minItems=1"`
	// Confirm is the question to answer when a file of the check changed.
	Confirm string `yaml:"confirm" json:"confirm,omitempty" default:"NAME changed. Continue?"`
	// Instructions are shown when the answer to the question is no: what
	// to do before promoting again, such as the command that applies the
	// infrastructure.
	Instructions string `yaml:"instructions" json:"instructions,omitempty"`
}

// PromoteRequires is what a CI/CD service must tell before a promotion.
type PromoteRequires struct {
	// GitHubActions requires a workflow run of GitHub Actions, read with
	// the `gh` command.
	GitHubActions *PromoteGitHubActions `yaml:"githubActions" json:"githubActions,omitempty"`
}

// PromoteGitHubActions requires that a workflow of GitHub Actions
// succeeded for the commit that is promoted.
type PromoteGitHubActions struct {
	// Workflow is the file name of the workflow, such as `pipeline.yaml`.
	// Its latest run for the commit on the branch of `from` must have
	// succeeded.
	Workflow string `yaml:"workflow" json:"workflow" schema:"required"`
	// Job is the name of a job of that run that must have succeeded too,
	// such as the job that releases the images.
	Job string `yaml:"job" json:"job,omitempty"`
	// Idle requires that no run of the workflow is in progress on the
	// branch of the environment.
	Idle bool `yaml:"idle" json:"idle,omitempty"`
}

// branchPattern is a branch name that is safe in a refspec: no spaces,
// no leading dash and none of the characters that Git gives a meaning.
var branchPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/-]*$`)

// ValidBranch reports whether name can be the branch of an environment.
func ValidBranch(name string) bool {
	return branchPattern.MatchString(name) && !strings.Contains(name, "..") &&
		!strings.Contains(name, "//") && !strings.HasSuffix(name, "/") &&
		!strings.HasSuffix(name, ".lock") && !strings.HasSuffix(name, ".")
}

func validateBranch(branch string) error {
	if branch == "" || ValidBranch(branch) {
		return nil
	}

	return entry(errors.New("use the name of a Git branch, such as main or release/1.x"), "branch")
}

func (promote *Promote) validate(
	environment, branch string,
	environments []string,
	links map[string]Link,
) error {
	if promote == nil {
		return nil
	}

	var problems []error

	switch {
	case promote.From == "":
		problems = append(
			problems,
			entry(errors.New("name the environment to promote from"), "promote", "from"),
		)
	case promote.From == environment:
		problems = append(
			problems,
			entry(errors.New("name another environment than this one"), "promote", "from"),
		)
	case !slices.Contains(environments, promote.From):
		problems = append(problems, entry(
			fmt.Errorf("%s is not an environment of this file", promote.From), "promote", "from",
		))
	}

	if branch == "" {
		problems = append(problems, entry(
			errors.New("set branch, the branch of the environment, next to promote"), "promote",
		))
	}

	if _, found := links[promote.Link]; promote.Link != "" && !found {
		problems = append(problems, entry(
			fmt.Errorf("%s is not a link of links", promote.Link), "promote", "link",
		))
	}

	if promote.Method != "" && promote.Method != PromoteFastForward {
		problems = append(
			problems,
			entry(errors.New("set method to fast-forward, or leave it out"), "promote", "method"),
		)
	}

	if promote.Remote != "" && !ValidName(promote.Remote) {
		problems = append(
			problems,
			entry(errors.New("use the name of a Git remote, such as origin"), "promote", "remote"),
		)
	}

	for index, check := range promote.Checks {
		at := fmt.Sprintf("checks[%d]", index)

		if strings.TrimSpace(check.Name) == "" {
			problems = append(problems, entry(errors.New("name the check"), "promote", at, "name"))
		}

		if len(check.Paths) == 0 {
			problems = append(
				problems,
				entry(errors.New("list the paths of the check"), "promote", at, "paths"),
			)
		}

		for _, pattern := range check.Paths {
			if !validPathPattern(pattern) {
				problems = append(problems, entry(
					fmt.Errorf(
						"%q is not a path pattern: use a relative path with /, * and **",
						pattern,
					),
					"promote",
					at,
					"paths",
				))
			}
		}
	}

	if actions := promote.githubActions(); actions != nil {
		if strings.TrimSpace(actions.Workflow) == "" ||
			strings.ContainsAny(actions.Workflow, "/?#& ") {
			problems = append(problems, entry(
				errors.New("name the workflow file, such as pipeline.yaml"),
				"promote", "requires", "githubActions", "workflow",
			))
		}
	} else if promote.Watch {
		problems = append(problems, entry(
			errors.New("watch needs requires.githubActions, which names the workflow to follow"),
			"promote", "watch",
		))
	}

	return errors.Join(problems...)
}

func (promote *Promote) githubActions() *PromoteGitHubActions {
	if promote == nil || promote.Requires == nil {
		return nil
	}

	return promote.Requires.GitHubActions
}

// GitHubActions returns the workflow that the promotion requires, or nil.
func (promote Promote) GitHubActions() *PromoteGitHubActions { return promote.githubActions() }

// RemoteName is the Git remote of the promotion.
func (promote Promote) RemoteName() string {
	if promote.Remote == "" {
		return PromoteRemote
	}

	return promote.Remote
}

// Question is the question of the check.
func (check PromoteCheck) Question() string {
	if check.Confirm != "" {
		return check.Confirm
	}

	return check.Name + " changed. Continue?"
}

// Matches reports whether a changed file is one of the check.
func (check PromoteCheck) Matches(file string) bool {
	return slices.ContainsFunc(check.Paths, func(pattern string) bool {
		return matchPath(pattern, file)
	})
}

func validPathPattern(pattern string) bool {
	if pattern == "" || strings.HasPrefix(pattern, "/") || strings.Contains(pattern, "\\") {
		return false
	}

	for _, part := range strings.Split(strings.TrimSuffix(pattern, "/"), "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}

		if _, err := path.Match(part, ""); err != nil {
			return false
		}
	}

	return true
}

// matchPath matches file, a path with slashes, against pattern: * is a
// part of a name, ** any number of directories, and a pattern that ends
// in / everything under the directory.
func matchPath(pattern, file string) bool {
	if strings.HasSuffix(pattern, "/") {
		pattern += "**"
	}

	return matchParts(strings.Split(pattern, "/"), strings.Split(file, "/"))
}

func matchParts(pattern, file []string) bool {
	if len(pattern) == 0 {
		return len(file) == 0
	}

	if pattern[0] == "**" {
		for skip := 0; skip <= len(file); skip++ {
			if matchParts(pattern[1:], file[skip:]) {
				return true
			}
		}

		return false
	}

	if len(file) == 0 {
		return false
	}

	if matched, err := path.Match(pattern[0], file[0]); err != nil || !matched {
		return false
	}

	return matchParts(pattern[1:], file[1:])
}
