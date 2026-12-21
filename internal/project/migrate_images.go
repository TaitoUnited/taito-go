package project

import (
	"cmp"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// preparedImage is an image that a command of the Bash version built from
// another directory or with another Dockerfile than those of its target:
// artifact prepare:TARGET:ENV TAG DOCKERTARGET SAVE CONTEXT SERVICE_DIR
// DOCKERFILE, as the docker plugin read its arguments. Without them it
// built ./TARGET with ./TARGET/Dockerfile.build, or ./TARGET/Dockerfile
// when there was no Dockerfile.build.
type preparedImage struct {
	target, context, dockerfile, stage string
	use                                Use
}

// artifactPrepare matches artifact prepare with its target and the
// arguments after the address.
var artifactPrepare = regexp.MustCompile(
	`\bartifact[ \t]+prepare:([A-Za-z0-9_-]+)(?::(?:\$\{\{[^}]*\}\}|[^\s"'])*)?((?:[ \t]+[^\n#]*)?)`,
)

// preparedImages finds the artifact prepare commands of the scanned files
// and of the docker steps of the workflows that name a build context, a
// service directory, a Dockerfile or a Docker target of their own.
func (m *migrator) preparedImages() []preparedImage {
	var found []preparedImage

	add := func(text string, use Use) {
		for _, match := range artifactPrepare.FindAllStringSubmatch(text, -1) {
			if image, own := preparedFrom(match[1], match[2]); own {
				image.use = use
				found = append(found, image)
			}
		}
	}

	for _, file := range slices.Sorted(func(yield func(string) bool) {
		for file := range m.usage.files {
			if !yield(file) {
				return
			}
		}
	}) {
		scanned := m.usage.files[file]
		trimmed := make([]string, len(scanned.lines))

		for index, line := range scanned.lines {
			trimmed[index] = strings.TrimRight(line, "\r\n")

			if !scanned.comment[index] {
				add(
					trimmed[index],
					Use{File: file, Line: index + 1, Text: strings.TrimSpace(trimmed[index])},
				)
			}
		}

		if scanned.kind == kindWorkflow {
			// A command over several lines of a docker step, which the
			// lines alone do not show.
			for _, step := range dockerSteps(trimmed) {
				if step.args != "" && !slices.ContainsFunc(step.argLines, func(index int) bool {
					return artifactPrepare.MatchString(trimmed[index])
				}) {
					add(step.args, Use{File: file, Line: step.uses + 1, Text: "args: " + step.args})
				}
			}
		}
	}

	return found
}

// preparedFrom reads the arguments of artifact prepare of target, and
// tells whether they name a directory, a Dockerfile or a stage other
// than the defaults.
func preparedFrom(target, arguments string) (preparedImage, bool) {
	var values []string

	for rest := strings.TrimSpace(arguments); rest != ""; {
		token := shellToken.FindString(rest)

		if token == "" {
			break
		}

		values = append(values, unquote(token))
		rest = strings.TrimSpace(rest[len(token):])
	}

	argument := func(index int) string {
		if index < len(values) {
			return values[index]
		}

		return ""
	}

	context := cleanDirectory(argument(3), target)
	service := cleanDirectory(argument(4), target)
	dockerfile := argument(5)
	image := preparedImage{target: target, context: context, stage: argument(1)}

	if dockerfile != "" {
		image.dockerfile = path.Join(service, dockerfile)
	}

	return image, image.stage != "" || dockerfile != "" || context != target || service != target
}

// cleanDirectory is a directory of the Bash version relative to the
// project, or the default when it is empty.
func cleanDirectory(directory, fallback string) string {
	return path.Clean(cmp.Or(directory, fallback))
}

// bakeTargetText is the Bake target that builds an image as the Bash
// version built it.
func (image preparedImage) bakeTargetText() string {
	text := `target "` + image.target + `" { context = "` + image.context + `"`

	if image.dockerfile != "" {
		relative, err := filepath.Rel(image.context, image.dockerfile)

		if err != nil {
			relative = image.dockerfile
		}

		text += ` dockerfile = "` + filepath.ToSlash(relative) + `"`
	}

	if image.stage != "" {
		text += ` target = "` + image.stage + `"`
	}

	return text + " }"
}
