package project

import (
	"reflect"
	"strings"
	"testing"
)

func TestVersionMatches(t *testing.T) {
	for _, test := range []struct {
		required, version string
		want              bool
	}{
		{"1.15", "1.15.8", true}, {"1.15", "1.15", true}, {"1.15", "1.16.0", false}, {"1.1", "1.15.0", false},
		{"4", "4.3.2", true}, {"4", "14.0", false}, {"1.15.8", "1.15", false}, {"4", "", false},
	} {
		if got := VersionMatches(test.required, test.version); got != test.want {
			t.Errorf("VersionMatches(%q, %q) = %v", test.required, test.version, got)
		}
	}
}

// TestToolsValidation locates the problems of the tools section.
func TestToolsValidation(t *testing.T) {
	err := check("version: 1\ntools:\n  image: 'a b'\n  versions: {helm: x, nope: '1'}\n")

	for _, want := range []string{
		"taito.yaml:3:3: tools.image must be an image reference",
		"taito.yaml:4:14: tools.versions.helm must be a version",
		`taito.yaml:4:23: tools.versions has an unknown tool "nope"`,
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error %v, want %q", err, want)
		}
	}
}

// TestToolsVariantValidation rejects a variant that the image does not
// have.
func TestToolsVariantValidation(t *testing.T) {
	if err := check(
		"version: 1\ntools:\n  image: example.com/tools:{variant}-1\n  variant: gcp\n",
	); err != nil {
		t.Errorf("gcp: %v", err)
	}

	if err := check("version: 1\ntools:\n  variant: google\n"); err == nil ||
		!strings.Contains(
			err.Error(),
			`taito.yaml:3:3: tools.variant must be one of base, gcp, aws, azure, all, not "google"`,
		) {
		t.Errorf("google: %v", err)
	}
}

// TestToolsVariantOfProject maps the clouds of the base settings and of
// every environment to a variant of the tools image.
func TestToolsVariantOfProject(t *testing.T) {
	for name, test := range map[string]struct {
		config, variant string
		uses            []CloudUse
	}{
		"none": {config: "compose: {projectName: demo}\nkubernetes: {context: kind-dev, namespace: ns}\n", variant: ToolsBase},
		"cloud run": {
			config:  "cloudRun: {project: p, region: r}\n",
			variant: ToolsGCP, uses: []CloudUse{{ToolsGCP, []string{"cloudRun"}}},
		},
		"cloud sql and secret manager": {
			config: "databases:\n  db:\n    dialect: postgres\n    host: 127.0.0.1\n    name: db\n" +
				"    proxy: {cloudSQL: {project: p, region: r, instance: i}}\n" +
				"secrets:\n  key: {google: {project: p, name: key}}\n",
			variant: ToolsGCP, uses: []CloudUse{{ToolsGCP, []string{"databases.db.proxy.cloudSQL", "secrets.key.google"}}},
		},
		"gke in one environment": {
			config:  "environments:\n  prod:\n    kubernetes: {context: gke_p_europe-north1_c, namespace: ns}\n",
			variant: ToolsGCP, uses: []CloudUse{{ToolsGCP, []string{"kubernetes.context"}}},
		},
		"eks": {
			config:  "kubernetes: {context: 'arn:aws:eks:eu-west-1:1:cluster/c', namespace: ns}\n",
			variant: ToolsAWS, uses: []CloudUse{{ToolsAWS, []string{"kubernetes.context"}}},
		},
		"1.x azure": {
			config:  "legacy:\n  plugins: [docker, 'azure-db:-local']\n  variables: {taito_provider: azure}\n",
			variant: ToolsAzure, uses: []CloudUse{{ToolsAzure, []string{"legacy.plugins", "legacy.variables.taito_provider"}}},
		},
		"two clouds": {
			config: "cloudRun: {project: p, region: r}\nenvironments:\n  aws:\n" +
				"    kubernetes: {context: 'arn:aws:eks:eu-west-1:1:cluster/c', namespace: ns}\n",
			variant: ToolsAll, uses: []CloudUse{{ToolsGCP, []string{"cloudRun"}}, {ToolsAWS, []string{"kubernetes.context"}}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			file, err := parseConfig([]byte("version: 1\n" + test.config))

			if err != nil {
				t.Fatal(err)
			}

			uses := file.Clouds()

			if !reflect.DeepEqual(uses, test.uses) {
				t.Errorf("clouds %v, want %v", uses, test.uses)
			}

			if got := ToolsVariant(uses); got != test.variant {
				t.Errorf("variant %q, want %q", got, test.variant)
			}
		})
	}
}

// TestToolsVariantOfZone takes the cloud of a zone from its provider.
func TestToolsVariantOfZone(t *testing.T) {
	for provider, want := range map[string]string{"gcp": ToolsGCP, "aws": ToolsAWS, "azure": ToolsAzure, "do": ToolsBase} {
		config := Effective{Zone: &Zone{Name: "z", Provider: provider}}

		if got := ToolsVariant(config.Clouds()); got != want {
			t.Errorf("zone on %s: %q, want %q", provider, got, want)
		}
	}
}
