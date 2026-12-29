package ops

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/image"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// BakeOptions are the options of ImageBake.
type BakeOptions struct {
	// ImageTag is passed in the variable that imageTagVariable names.
	ImageTag string
	// Push pushes what the build produced to its registry.
	Push bool
}

func imageTarget(config project.Effective, alias string) (project.Image, error) {
	target, ok := config.Images[alias]

	if !ok {
		return target, fmt.Errorf("configure image target %q in %s", alias, config.Path)
	}

	return target, nil
}

func checkImageTag(imageTag string) error {
	if !ValidImageTag(imageTag) {
		return fmt.Errorf(
			"invalid image tag %q: use letters, digits, '_', '.' and '-', at most 128 characters",
			imageTag,
		)
	}

	return nil
}

// ImageReference returns the reference of the image target alias with
// imageTag: its repository and the tag.
func ImageReference(config project.Effective, alias, imageTag string) (string, error) {
	target, err := imageTarget(config, alias)

	if err != nil {
		return "", err
	}

	if target.Repository == "" {
		return "", fmt.Errorf(
			"set images.%s.repository, the repository of the image without a tag, so that Taito "+
				"knows where the image is",
			alias,
		)
	}

	if imageTag == "" {
		return "", errors.New("give the tag of the image with --image-tag")
	}

	if err := checkImageTag(imageTag); err != nil {
		return "", err
	}

	return target.Reference(imageTag), nil
}

// ImageInspect asks the registry for the image at reference. It fails
// when the registry has no such image, and when it cannot be asked.
func ImageInspect(config project.Effective, reference string) process.Command {
	return process.New(config.Directory, "docker", "buildx", "imagetools", "inspect", reference)
}

// ImageBake builds the image target alias with docker buildx bake. A
// non-empty image tag is passed in the environment variable that
// imageTagVariable names, which Bake reads only for a variable that the
// Bake file declares; ImageBake checks the declaration, so that the tag
// is never silently left out. The Bake file gets the variables of the
// project too, for the variables that it declares.
func ImageBake(
	config project.Effective,
	alias string,
	options BakeOptions,
) (process.Command, error) {
	target, err := imageTarget(config, alias)

	if err != nil {
		return process.Command{}, err
	}

	if target.BakeFile == "" {
		return process.Command{}, fmt.Errorf("configure a Bake file for image target %q", alias)
	}

	file := filepath.Join(config.Directory, target.BakeFile)
	step := image.BakeFile(config.Directory, file, target.Builder, options.Push, target.BakeTarget)
	imageTag := options.ImageTag

	if imageTag == "" {
		step.Inherited = ProjectEnvironment(config, "")

		return step, nil
	}

	if err := checkImageTag(imageTag); err != nil {
		return process.Command{}, err
	}

	step.Inherited = ProjectEnvironment(config, imageTag)

	// A Bake file that takes the whole reference needs no tag variable.
	if target.ImageTagVariable == "" {
		variable := project.TaitoImageVariable(alias)

		if target.Repository != "" {
			declared, err := image.BakeDeclares(file, variable)

			if err != nil {
				return process.Command{}, err
			}

			if declared {
				return step, nil
			}
		}

		return process.Command{}, fmt.Errorf(
			"set images.%s.imageTagVariable to the variable of %s that holds the tag, such as TAG, "+
				"to pass --image-tag",
			alias,
			target.BakeFile,
		)
	}

	declared, err := image.BakeDeclares(file, target.ImageTagVariable)

	if err != nil {
		return process.Command{}, err
	}

	if !declared {
		return process.Command{}, fmt.Errorf(
			"%s does not declare variable %s, so Docker Bake would ignore --image-tag; "+
				"add variable \"%s\" {} to it, or change images.%s.imageTagVariable",
			target.BakeFile,
			target.ImageTagVariable,
			target.ImageTagVariable,
			alias,
		)
	}

	step.Environment = append(step.Environment, target.ImageTagVariable+"="+imageTag)

	return step, nil
}

// ImagePromotion is the copy that image promote makes for one image.
type ImagePromotion struct {
	Alias string
	From  string
	To    string
	// Tagged tells whether the references use ${image.tag}.
	Tagged bool
}

// Command copies the image without pulling it.
func (promotion ImagePromotion) Command(config project.Effective) (process.Command, error) {
	return image.Promotion(config.Directory, promotion.From, promotion.To)
}

// PromotedImages names the image targets that have a promotion, sorted.
func PromotedImages(config project.Effective) []string {
	names := slices.Sorted(maps.Keys(config.Images))

	return slices.DeleteFunc(names, func(name string) bool {
		return config.Images[name].Promote == nil
	})
}

// ImagePromote returns the copy of the image target alias, with
// ${image.repository} and ${image.tag} of its references replaced.
func ImagePromote(config project.Effective, alias, imageTag string) (ImagePromotion, error) {
	promotion := ImagePromotion{Alias: alias}
	target, err := imageTarget(config, alias)

	if err != nil {
		return promotion, err
	}

	if target.Promote == nil {
		return promotion, fmt.Errorf("configure a promotion for image target %q", alias)
	}

	if imageTag != "" {
		if err := checkImageTag(imageTag); err != nil {
			return promotion, err
		}
	}

	expand := func(setting, reference string) (string, error) {
		if imageTag == "" && strings.Contains(reference, project.ImageTagVariable) {
			return "", fmt.Errorf(
				"images.%s.promote.%s uses %s: give the tag with --image-tag",
				alias,
				setting,
				project.ImageTagVariable,
			)
		}

		return strings.NewReplacer(
			project.ImageRepositoryVariable, target.Repository,
			project.ImageTagVariable, imageTag,
		).Replace(reference), nil
	}

	if promotion.From, err = expand("from", target.Promote.From); err != nil {
		return promotion, err
	}

	if promotion.To, err = expand("to", target.Promote.To); err != nil {
		return promotion, err
	}

	promotion.Tagged = strings.Contains(
		target.Promote.From+target.Promote.To, project.ImageTagVariable,
	)

	if promotion.From == promotion.To {
		return promotion, fmt.Errorf(
			"images.%s.promote copies %s to itself; make from and to differ",
			alias,
			promotion.From,
		)
	}

	return promotion, nil
}

// imageReferences returns the TAITO_IMAGE_<NAME> entries of the images
// that have a repository, for imageTag, sorted.
func imageReferences(config project.Effective, imageTag string) []string {
	var entries []string

	for _, name := range slices.Sorted(maps.Keys(config.Images)) {
		if reference := config.Images[name].Reference(imageTag); reference != "" {
			entries = append(entries, project.TaitoImageVariable(name)+"="+reference)
		}
	}

	return entries
}

// isImageReference tells whether name is the TAITO_IMAGE_<NAME> value of
// an image of config that has a repository.
func isImageReference(config project.Effective, name string) bool {
	for alias, target := range config.Images {
		if target.Repository != "" && project.TaitoImageVariable(alias) == name {
			return true
		}
	}

	return false
}
