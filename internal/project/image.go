package project

import (
	"fmt"
	"strings"
)

// Image is a container image that `taito-go image bake` builds with Docker Bake and
// `taito-go image promote` copies to a release reference. Set `bakeFile`, `promote`
// or both.
type Image struct {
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

// ImagePromotion copies an image from one reference to another.
type ImagePromotion struct {
	// From is the image reference to copy.
	From string `yaml:"from" schema:"required,pattern=imageReference"`
	// To is the image reference to copy to. It must differ from `from`.
	To string `yaml:"to" schema:"required,pattern=imageReference"`
}

func validateImages(images map[string]Image) error {
	return validateEach(images, "image", []string{"images"}, Image.validate)
}

func (image Image) validate(alias string) error {
	if image.BakeFile == "" && image.Promote == nil {
		return fmt.Errorf("images entry %q needs a Bake file or promotion", alias)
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
