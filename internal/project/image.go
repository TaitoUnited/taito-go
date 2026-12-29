package project

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Image is a container image that `taito-go image bake` builds with Docker Bake and
// `taito-go image promote` copies to a release reference. Set `bakeFile`, `promote`,
// `repository`, or several of them.
type Image struct {
	// Repository is the repository of the image in its registry, without a
	// tag, such as `europe-north1-docker.pkg.dev/acme/shop/server`. With
	// it and an image tag, Taito knows the reference of the image:
	// `taito-go image exists` looks it up, `image bake --unless-exists`
	// skips a build that the registry has, `promote` reads it as
	// `${image.repository}`, and tasks, Compose files and rendered files
	// get the reference as `TAITO_IMAGE_NAME`, with the name of the image
	// in upper case.
	Repository string `yaml:"repository" schema:"pattern=imageReference"`
	// BakeFile is the Docker Bake file, relative to the project root.
	BakeFile string `yaml:"bakeFile" schema:"pattern=relativePath"`
	// BakeTarget is the target of the Bake file to build. It is required
	// with `bakeFile`.
	BakeTarget string `yaml:"bakeTarget" schema:"pattern=name"`
	// Builder is the Buildx builder to build with.
	Builder string `yaml:"builder" schema:"pattern=name" default:"the current Buildx builder"`
	// ImageTagVariable is the variable of the Bake file that gets the
	// `--image-tag` of `taito-go image bake`, such as `TAG`. Docker Bake sets a
	// variable from the environment variable of the same name only when the
	// file declares it, so the Bake file must declare it, as in
	// `variable "TAG" {}`.
	ImageTagVariable string `yaml:"imageTagVariable" schema:"pattern=variable"`
	// Promote copies a built image to another reference.
	Promote *ImagePromotion `yaml:"promote"`
}

// ImagePromotion copies an image from one reference to another. Both
// references may use `${image.repository}`, the `repository` of the image,
// and `${image.tag}`, the `--image-tag` of `taito-go image promote`, as in
// `${image.repository}:${image.tag}-untested`.
type ImagePromotion struct {
	// From is the image reference to copy.
	From string `yaml:"from" schema:"required,pattern=imageReference"`
	// To is the image reference to copy to. It must differ from `from`.
	To string `yaml:"to" schema:"required,pattern=imageReference"`
}

// The variables of promote.from and promote.to.
const (
	ImageRepositoryVariable = "${image.repository}"
	ImageTagVariable        = "${image.tag}"
)

// Reference returns the reference of the image with tag, or "" for an
// image without a repository.
func (image Image) Reference(tag string) string {
	if image.Repository == "" || tag == "" {
		return ""
	}

	return image.Repository + ":" + tag
}

// TaitoImageVariable is the variable that holds the reference of the image
// name for the image tag of a command, such as TAITO_IMAGE_SERVER.
func TaitoImageVariable(name string) string { return "TAITO_IMAGE_" + TaitoDatabaseSegment(name) }

func validateImages(images map[string]Image) error {
	problems := []error{validateEach(images, "image", []string{"images"}, Image.validate)}
	variables := map[string]string{}

	// Each image with a repository has a value of its own.
	for _, name := range slices.Sorted(maps.Keys(images)) {
		if images[name].Repository == "" {
			continue
		}

		variable := TaitoImageVariable(name)

		if other, taken := variables[variable]; taken {
			problems = append(problems, entry(
				fmt.Errorf(
					"images %q and %q both get the value %s; rename one of them",
					other,
					name,
					variable,
				),
				"images",
				name,
			))

			continue
		}

		variables[variable] = name
	}

	return errors.Join(problems...)
}

func (image Image) validate(alias string) error {
	if image.BakeFile == "" && image.Promote == nil && image.Repository == "" {
		return fmt.Errorf("images entry %q needs a Bake file, a promotion or a repository", alias)
	}

	if image.Repository != "" && TaitoImageVariable(alias) == TaitoImageTag {
		return fmt.Errorf(
			"images entry %q cannot have a repository: its reference would be %s, the tag itself; "+
				"rename the image",
			alias,
			TaitoImageTag,
		)
	}

	// A tag or a digest would make the reference of every tag wrong.
	if name := image.Repository[strings.LastIndex(image.Repository, "/")+1:]; image.Repository != "" &&
		(!validImageReference(image.Repository) || strings.ContainsAny(name, ":@")) {
		return fmt.Errorf(
			"images entry %q needs a repository without a tag, such as registry.example.com/shop/%s",
			alias,
			alias,
		)
	}

	if image.BakeFile != "" || image.BakeTarget != "" || image.Builder != "" {
		if !localPath(image.BakeFile) || !ValidName(image.BakeTarget) {
			return fmt.Errorf("images entry %q needs a relative Bake file and valid target", alias)
		}

		if image.Builder != "" && !ValidName(image.Builder) {
			return fmt.Errorf("images entry %q has an invalid builder name", alias)
		}
	}

	if image.ImageTagVariable != "" &&
		(image.BakeFile == "" || !environmentVariableName.MatchString(image.ImageTagVariable)) {
		return fmt.Errorf(
			"images entry %q needs a bakeFile and an environment variable name for imageTagVariable",
			alias,
		)
	}

	if promotion := image.Promote; promotion != nil {
		if !validImageReference(promotion.From) || !validImageReference(promotion.To) ||
			promotion.From == promotion.To {
			return fmt.Errorf(
				"images entry %q needs distinct source and destination image references",
				alias,
			)
		}

		if image.Repository == "" &&
			strings.Contains(promotion.From+promotion.To, ImageRepositoryVariable) {
			return fmt.Errorf(
				"images entry %q uses %s in promote and sets no repository",
				alias,
				ImageRepositoryVariable,
			)
		}
	}

	return nil
}

// ValidImageReference tells whether image can be passed to docker as an
// image: one word that is not an option.
func ValidImageReference(image string) bool { return validImageReference(image) }

func validImageReference(image string) bool {
	return image != "" && !strings.HasPrefix(image, "-") &&
		!strings.ContainsAny(image, " \t\r\n\x00")
}
