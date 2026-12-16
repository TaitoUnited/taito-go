package ops

import (
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// commands returns the commands of steps as lines: check, password, run
// and then, each with its kind first.
func signInLines(steps []SignInStep) []string {
	var lines []string

	add := func(kind string, args []string) {
		if args != nil {
			lines = append(lines, kind+" "+strings.Join(args, " "))
		}
	}

	for _, step := range steps {
		add("check", step.Check)
		add("password", step.Password)
		add("run", step.Run)

		for _, then := range step.Then {
			add("then", then)
		}

		if step.Manual != "" {
			lines = append(lines, "manual "+step.Manual)
		}
	}

	return lines
}

func TestSignIn(t *testing.T) {
	promote := func(from, to string) map[string]project.Image {
		return map[string]project.Image{
			"server": {Promote: &project.ImagePromotion{From: from, To: to}},
		}
	}

	google := project.Effective{
		Kubernetes: &project.Kubernetes{Context: "gke_demo-dev_europe-north1_common"},
		Databases: map[string]project.Database{"main": {Proxy: &project.DatabaseProxy{
			CloudSQL: &project.CloudSQLProxy{Project: "demo-sql", Instance: "common"},
		}}},
		Images: promote(
			"europe-north1-docker.pkg.dev/demo-dev/demo/server:a",
			"eu.gcr.io/demo-dev/server:b",
		),
	}

	amazon := project.Effective{
		Kubernetes: &project.Kubernetes{
			Context: "arn:aws:eks:eu-north-1:123456789012:cluster/common",
		},
		Secrets: map[string]project.Secret{
			"api-key": {AWS: &project.AWSSecret{Name: "api-key", Profile: "demo"}},
		},
		Images: promote("123456789012.dkr.ecr.eu-north-1.amazonaws.com/server:a", "alpine:3"),
	}

	azure := project.Effective{
		Kubernetes: &project.Kubernetes{Context: "demo-aks"},
		Images:     promote("demo.azurecr.io/server:a", "library/alpine:3"),
	}

	for _, test := range []struct {
		name      string
		config    project.Effective
		container bool
		want      []string
	}{
		{name: "nothing", config: project.Effective{Compose: &project.Compose{}}},
		{
			name:   "google",
			config: google,
			want: []string{
				"check gcloud auth print-access-token --quiet",
				"run gcloud auth login",
				"check gcloud auth application-default print-access-token --quiet",
				"run gcloud auth application-default login",
				"then gcloud auth application-default set-quota-project demo-dev",
				"check kubectl config get-contexts gke_demo-dev_europe-north1_common",
				"run gcloud container clusters get-credentials common --project demo-dev --location europe-north1",
				"run gcloud auth configure-docker eu.gcr.io,europe-north1-docker.pkg.dev --quiet",
			},
		},
		{
			name:      "google in a container",
			config:    google,
			container: true,
			want: []string{
				"check gcloud auth print-access-token --quiet",
				"run gcloud auth login --no-launch-browser",
				"check gcloud auth application-default print-access-token --quiet",
				"run gcloud auth application-default login --no-launch-browser",
				"then gcloud auth application-default set-quota-project demo-dev",
				"check kubectl config get-contexts gke_demo-dev_europe-north1_common",
				"run gcloud container clusters get-credentials common --project demo-dev --location europe-north1",
				"password gcloud auth print-access-token --quiet",
				"run docker login --username oauth2accesstoken --password-stdin https://eu.gcr.io",
				"password gcloud auth print-access-token --quiet",
				"run docker login --username oauth2accesstoken --password-stdin https://europe-north1-docker.pkg.dev",
			},
		},
		{
			// Cloud Run alone needs no application default credentials.
			name: "cloud run",
			config: project.Effective{
				CloudRun: &project.CloudRun{Project: "demo-prod", Region: "europe-north1"},
			},
			want: []string{
				"check gcloud auth print-access-token --quiet",
				"run gcloud auth login",
			},
		},
		{
			name:   "aws",
			config: amazon,
			want: []string{
				"check aws sts get-caller-identity --profile demo",
				"run aws sso login --profile demo",
				"check kubectl config get-contexts arn:aws:eks:eu-north-1:123456789012:cluster/common",
				"run aws eks update-kubeconfig --name common --region eu-north-1 --profile demo",
				"password aws ecr get-login-password --region eu-north-1 --profile demo",
				"run docker login --username AWS --password-stdin 123456789012.dkr.ecr.eu-north-1.amazonaws.com",
			},
		},
		{
			name:   "azure",
			config: azure,
			want: []string{
				"check az account show --output none",
				"run az login",
				"run az acr login --name demo",
				"check kubectl config get-contexts demo-aks",
				"manual run az aks get-credentials --resource-group GROUP --name CLUSTER --context demo-aks",
			},
		},
		{
			name:      "azure in a container",
			config:    azure,
			container: true,
			want: []string{
				"check az account show --output none",
				"run az login --use-device-code",
				"password az acr login --name demo --expose-token --query accessToken --output tsv",
				"run docker login --username " + acrUser + " --password-stdin demo.azurecr.io",
				"check kubectl config get-contexts demo-aks",
				"manual run az aks get-credentials --resource-group GROUP --name CLUSTER --context demo-aks",
			},
		},
		{
			// A cluster of no cloud: only the context is checked.
			name:   "another cluster",
			config: project.Effective{Kubernetes: &project.Kubernetes{Context: "office"}},
			want: []string{
				"check kubectl config get-contexts office",
				"manual add the context to your kubeconfig with the tool of the provider of the cluster",
			},
		},
	} {
		got := signInLines(SignIn(test.config, SignInOptions{Container: test.container}))

		if !slices.Equal(got, test.want) {
			t.Errorf("%s:\n got %s\nwant %s", test.name,
				strings.Join(got, "\n     "), strings.Join(test.want, "\n     "))
		}
	}
}

// A context that only looks like one of GKE names no cluster to fetch.
func TestSignInIgnoresMalformedContexts(t *testing.T) {
	for _, context := range []string{"gke_demo", "gke_a_b_c_d", "gke_a b_c_d"} {
		steps := SignIn(project.Effective{
			Kubernetes: &project.Kubernetes{Context: context},
		}, SignInOptions{})

		for _, step := range steps {
			if len(step.Run) > 3 && step.Run[2] == "clusters" {
				t.Errorf("%q: %q", context, step.Run)
			}
		}
	}
}
