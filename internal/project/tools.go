package project

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// VersionedTools are the tools whose versions a project can require.
var VersionedTools = []string{
	"cloud-sql-proxy",
	"docker",
	"docker buildx",
	"docker compose",
	"gcloud",
	"git",
	"helm",
	"kubectl",
	"mysql",
	"psql",
	"sqitch",
	"terraform",
}

// Tools tells which versions of the programs that Taito runs the project
// needs.
type Tools struct {
	// Image is the tools image that Taito runs the tools of the project
	// in, such as an image of your organization with extra tools. A
	// developer who chose host mode (`TAITO_TOOLS=host`) runs the tools
	// from `PATH` instead. The environment variable `TAITO_TOOLS_IMAGE`
	// overrides it.
	//
	// `{variant}` in the image stands for the variant of the `taito-tools`
	// image that the project needs, such as `ghcr.io/acme/taito-tools:{variant}-1.0.0`:
	// `variant` below, or the one that Taito chooses from the clouds that
	// the project uses. An image without `{variant}` is used as it is.
	Image string `yaml:"image" schema:"pattern=imageReference"`
	// Variant is the variant of the `taito-tools` image: `base` (no cloud
	// CLI), `gcp`, `aws`, `azure` or `all` (every cloud CLI). By default
	// Taito chooses it from the clouds that the base settings and the
	// environments of the project use; set it when the project needs a
	// cloud CLI that Taito cannot see, such as for the providers of a
	// Terraform module. It applies to the default image and to an image with
	// `{variant}`, and not to an image without `{variant}`.
	Variant string `yaml:"variant" schema:"enum=base|gcp|aws|azure|all" default:"chosen from the clouds that the project uses"`
	// Versions maps tools to the version that the project needs, as a
	// version prefix: `"1.15"` accepts 1.15.0 and 1.15.8 but not 1.16.0,
	// and `"4"` accepts every 4.x version. `taito-go doctor` lists these
	// tools, and with `--strict` it fails when an installed version
	// differs.
	Versions map[string]string `yaml:"versions" schema:"keyenum=cloud-sql-proxy|docker|docker buildx|docker compose|gcloud|git|helm|kubectl|mysql|psql|sqitch|terraform"`
}

var versionPrefix = regexp.MustCompile(`^\d+(\.\d+){0,2}$`)

func (tools *Tools) validate() error {
	if tools == nil {
		return nil
	}

	var problems []error

	if tools.Image != "" && !validImageReference(tools.Image) {
		problem := errors.New("tools.image must be an image reference without spaces")
		problems = append(problems, entry(problem, "tools", "image"))
	}

	if tools.Variant != "" && !slices.Contains(ToolsVariants, tools.Variant) {
		problem := fmt.Errorf("tools.variant must be one of %s, not %q",
			strings.Join(ToolsVariants, ", "), tools.Variant)
		problems = append(problems, entry(problem, "tools", "variant"))
	}

	for _, name := range slices.Sorted(maps.Keys(tools.Versions)) {
		if !slices.Contains(VersionedTools, name) {
			problem := fmt.Errorf("tools.versions has an unknown tool %q; known tools: %s",
				name, strings.Join(VersionedTools, ", "))
			problems = append(problems, entry(problem, "tools", "versions", name))

			continue
		}

		if !versionPrefix.MatchString(tools.Versions[name]) {
			problem := fmt.Errorf(
				"tools.versions.%s must be a version such as \"4\", \"1.15\" or \"1.15.8\"",
				name,
			)
			problems = append(problems, entry(problem, "tools", "versions", name))
		}
	}

	return errors.Join(problems...)
}

// VersionMatches reports whether version, such as "1.15.8", starts with the
// numbers of required, such as "1.15".
func VersionMatches(required, version string) bool {
	want, have := strings.Split(required, "."), strings.Split(version, ".")

	return len(have) >= len(want) && slices.Equal(want, have[:len(want)])
}

// The variants of the taito-tools image: base has no cloud CLI, gcp, aws
// and azure add the CLI of one cloud, and all has them all.
const (
	ToolsBase  = "base"
	ToolsGCP   = "gcp"
	ToolsAWS   = "aws"
	ToolsAzure = "azure"
	ToolsAll   = "all"
)

// ToolsVariants are the variants of the taito-tools image.
var ToolsVariants = []string{ToolsBase, ToolsGCP, ToolsAWS, ToolsAzure, ToolsAll}

// clouds are the clouds that have a variant of their own, in the order of
// the layers of the image.
var clouds = []string{ToolsGCP, ToolsAWS, ToolsAzure}

// CloudNames are the names of the clouds of the variants, for messages.
var CloudNames = map[string]string{ToolsGCP: "Google Cloud", ToolsAWS: "AWS", ToolsAzure: "Azure"}

// CloudUse is a cloud whose CLI a project needs, with the settings of
// taito.yaml that show it.
type CloudUse struct {
	// Cloud is gcp, aws or azure.
	Cloud string
	// Settings are the paths of the settings, such as cloudRun or
	// secrets.api-key.google.
	Settings []string
}

// Clouds returns the clouds whose CLI config needs, in the order gcp, aws,
// azure: the Google Cloud CLI for Cloud Run, the Cloud SQL proxy, Google
// Secret Manager and a GKE context, the AWS CLI for an EKS context, and
// each for a zone or 1.x settings of its provider.
func (config Effective) Clouds() []CloudUse {
	found := map[string][]string{}
	add := func(cloud, setting string) { found[cloud] = append(found[cloud], setting) }

	if config.CloudRun != nil {
		add(ToolsGCP, "cloudRun")
	}

	for _, alias := range slices.Sorted(maps.Keys(config.Databases)) {
		if proxy := config.Databases[alias].Proxy; proxy != nil && proxy.CloudSQL != nil {
			add(ToolsGCP, "databases."+alias+".proxy.cloudSQL")
		}
	}

	for _, alias := range slices.Sorted(maps.Keys(config.Secrets)) {
		if config.Secrets[alias].Google != nil {
			add(ToolsGCP, "secrets."+alias+".google")
		}

		if config.Secrets[alias].AWS != nil {
			add(ToolsAWS, "secrets."+alias+".aws")
		}
	}

	if kubernetes := config.Kubernetes; kubernetes != nil {
		// gcloud names the contexts of GKE gke_PROJECT_LOCATION_CLUSTER.
		platform, _, _ := strings.Cut(kubernetes.Context, "_")

		switch {
		case platform == "gke":
			add(ToolsGCP, "kubernetes.context")
		case strings.HasPrefix(kubernetes.Context, "arn:aws:eks:"):
			add(ToolsAWS, "kubernetes.context")
		}
	}

	if zone := config.Zone; zone != nil && slices.Contains(clouds, zone.Provider) {
		add(zone.Provider, "zone.provider")
	}

	if legacy := config.Legacy; legacy != nil {
		if provider := legacy.Variables["taito_provider"]; slices.Contains(clouds, provider) {
			add(provider, "legacy.variables.taito_provider")
		}

		for _, plugin := range legacy.Plugins {
			name, _, _ := strings.Cut(plugin, ":")

			for _, cloud := range clouds {
				if name == cloud || strings.HasPrefix(name, cloud+"-") {
					add(cloud, "legacy.plugins")
				}
			}
		}
	}

	var uses []CloudUse

	for _, cloud := range clouds {
		if settings := found[cloud]; len(settings) > 0 {
			uses = append(uses, CloudUse{Cloud: cloud, Settings: slices.Compact(settings)})
		}
	}

	return uses
}

// Clouds returns the clouds whose CLI the project needs in its base
// settings or in any of its environments and environment patterns, with
// the settings that show
// each, so that every environment uses the same variant of the tools
// image. An environment that does not resolve is left out: the commands
// for it report its problems.
func (file File) Clouds() []CloudUse {
	found := map[string][]string{}
	configs := []Effective{}

	if config, err := file.ResolveBase(""); err == nil {
		configs = append(configs, config)
	}

	// A pattern, such as pr-*, counts by a name that it matches.
	for _, sample := range file.Samples("") {
		if config, err := file.Resolve(sample.Name); err == nil {
			configs = append(configs, config)
		}
	}

	for _, config := range configs {
		for _, use := range config.Clouds() {
			found[use.Cloud] = append(found[use.Cloud], use.Settings...)
		}
	}

	var uses []CloudUse

	for _, cloud := range clouds {
		if settings := found[cloud]; len(settings) > 0 {
			slices.Sort(settings)

			uses = append(uses, CloudUse{Cloud: cloud, Settings: slices.Compact(settings)})
		}
	}

	return uses
}

// ToolsVariant returns the variant of the tools image that has the CLIs of
// uses: base for none, the variant of the cloud for one, and all for more.
func ToolsVariant(uses []CloudUse) string {
	switch len(uses) {
	case 0:
		return ToolsBase
	case 1:
		return uses[0].Cloud
	default:
		return ToolsAll
	}
}
