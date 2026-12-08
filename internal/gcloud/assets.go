package gcloud

import (
	"fmt"
	"strings"

	"github.com/TaitoUnited/taito-cli/internal/process"
)

type Assets struct {
	Target      string
	Type        string
	ImageTag    string
	Bucket      string
	Prefix      string
	UntestedTag bool
}

func (assets Assets) Commands(directory string) ([]process.Command, error) {
	if !namePattern.MatchString(assets.Target) || !namePattern.MatchString(assets.ImageTag) ||
		!namePattern.MatchString(assets.Bucket) || strings.TrimSpace(assets.Prefix) == "" {
		return nil, fmt.Errorf("configure a target, image tag, asset bucket and prefix")
	}

	source, destination := "./tmp/"+assets.Target+".zip", assets.Target+".zip"
	arguments := []string{"gsutil", "cp"}

	switch assets.Type {
	case "function":
	case "static_content":
		source, destination = "./tmp/"+assets.Target+"/service", assets.Target

		arguments = append(arguments, "-r")
	default:
		return nil, fmt.Errorf("invalid Google Cloud asset type %q", assets.Type)
	}

	base := "gs://" + assets.Bucket + "/" + assets.Prefix + "/"
	tags := []string{assets.ImageTag}

	if assets.UntestedTag && !strings.HasSuffix(assets.ImageTag, "-untested") {
		tags = append(tags, assets.ImageTag+"-untested")
	}

	template := process.New(directory, arguments...).With(source)

	var commands []process.Command

	for _, tag := range tags {
		commands = append(commands, template.With(base+tag+"/"+destination))
	}

	return commands, nil
}
