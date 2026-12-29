package ops

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// variablesProject writes files into a new project directory and returns
// a configuration of it with variables, a database and a secret.
func variablesProject(t *testing.T, files map[string]string) project.Effective {
	t.Helper()

	root := t.TempDir()

	for name, content := range files {
		path := filepath.Join(root, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return project.Effective{
		Path:        filepath.Join(root, "taito.yaml"),
		Directory:   root,
		Environment: "dev",
		Name:        "shop",
		Variables:   map[string]string{"DOMAIN": "dev.example.com", "REPLICAS": "3", "zone": "z1"},
		Kubernetes:  &project.Kubernetes{Context: "ctx", Namespace: "shop-dev"},
		Databases: map[string]project.Database{
			"main": {Dialect: "postgres", Host: "db", Name: "shop_dev"},
		},
		Secrets: map[string]project.Secret{
			"token": {Kubernetes: &project.KubernetesSecret{Name: "s", Key: "k"}},
		},
	}
}

func TestProjectEnvironment(t *testing.T) {
	config := variablesProject(t, nil)
	want := []string{
		"DOMAIN=dev.example.com",
		"REPLICAS=3",
		"TAITO_DATABASE_MAIN_HOST=db",
		"TAITO_DATABASE_MAIN_NAME=shop_dev",
		"TAITO_DATABASE_MAIN_PORT=5432",
		"TAITO_DATABASE_MAIN_USER=shop_dev",
		"TAITO_ENV=dev",
		"TAITO_IMAGE_TAG=1.2.3",
		"TAITO_NAMESPACE=shop-dev",
		"TAITO_PROJECT=shop",
		"zone=z1",
	}

	if got := ProjectEnvironment(config, "1.2.3"); !slices.Equal(got, want) {
		t.Errorf("environment %q", got)
	}
}

func TestTerraformGetsVariablesBackendAndRenderedValues(t *testing.T) {
	config := variablesProject(t, map[string]string{
		"infra/main.tf":              "",
		"scripts/terraform.yaml":     "settings:\n  url: https://${DOMAIN}\n  replicas: ${REPLICAS}\n  tag: ${TAITO_IMAGE_TAG}\n",
		"scripts/terraform-dev.yaml": "settings:\n  env: ${TAITO_ENV}\n",
	})
	module := project.TerraformModule{
		Directory:      "infra",
		BackendConfigs: []string{"backend.hcl"},
		Backend:        map[string]any{"bucket": "shop-state", "prefix": "shop/dev"},
		Variables: map[string]any{
			"domain": "dev.example.com",
			"zones":  []any{"a", "b"},
			"labels": map[string]any{"team": "web"},
			// An explicit variable wins over the value that Taito passes.
			"taito_env": "shared",
		},
		ProjectVariables: []string{"REPLICAS"},
		SecretVariables:  map[string]string{"api_token": "token"},
		Render: &project.TerraformRender{
			Files: []string{
				"scripts/terraform.yaml",
				"scripts/terraform-dev.yaml",
				"scripts/none.yaml",
			},
		},
	}
	config.Deployments.Terraform = map[string]project.TerraformModule{"main": module}
	config.Images = map[string]project.Image{"web": {Repository: "registry.example.com/web"}}

	commands, err := Terraform(config, "main", "apply", "1.2.3")

	if err != nil {
		t.Fatal(err)
	}

	rendered := filepath.Join(
		config.Directory,
		".taito",
		"tmp",
		"rendered",
		"terraform-main-dev.tfvars.json",
	)
	backend := filepath.Join(config.Directory, "backend.hcl")
	want := "terraform init -reconfigure -backend-config=" + backend +
		" -backend-config=bucket=shop-state -backend-config=prefix=shop/dev\n" +
		"terraform apply -var-file=" + rendered

	if got := arguments(commands); got != want {
		t.Errorf("commands:\n%s\nwant:\n%s", got, want)
	}

	for _, command := range commands {
		shown := []string{
			"TF_DATA_DIR=.terraform/taito-go/dev",
			"TF_VAR_domain=dev.example.com",
			`TF_VAR_labels={"team":"web"}`,
			"TF_VAR_taito_env=shared",
			`TF_VAR_zones=["a","b"]`,
		}

		if !slices.Equal(command.Environment, shown) {
			t.Errorf("environment %q", command.Environment)
		}

		if !slices.Equal(command.SecretRefs, []string{"TF_VAR_api_token=token"}) {
			t.Errorf("secret refs %q", command.SecretRefs)
		}

		for _, entry := range []string{
			"TAITO_ENV=dev", "DOMAIN=dev.example.com", "TF_VAR_REPLICAS=3",
			"TF_VAR_taito_project=shop", "TF_VAR_taito_image_tag=1.2.3",
			"TF_VAR_taito_image_web=registry.example.com/web:1.2.3",
			"TF_VAR_taito_database_main_host=db",
		} {
			if !slices.Contains(command.Inherited, entry) {
				t.Errorf("inherited lacks %s: %q", entry, command.Inherited)
			}
		}

		// Only the selected project variables are input variables, and
		// taito_env has the value of variables.
		for _, entry := range command.Inherited {
			if strings.HasPrefix(entry, "TF_VAR_DOMAIN=") ||
				strings.HasPrefix(entry, "TF_VAR_taito_env=") {
				t.Errorf("inherited has %s", entry)
			}
		}

		if len(command.Files) != 1 || command.Files[0].Path != rendered ||
			command.Files[0].Parents != 3 || len(command.Files[0].Sources) != 2 {
			t.Fatalf("files %+v", command.Files)
		}
	}

	data := string(commands[1].Files[0].Data)

	for _, line := range []string{
		`"url": "https://dev.example.com"`, `"replicas": 3`, `"tag": "1.2.3"`, `"env": "dev"`,
	} {
		if !strings.Contains(data, line) {
			t.Errorf("rendered values lack %s:\n%s", line, data)
		}
	}

	// output reads the state only: no variables, no rendered file. With a
	// backend it selects the backend of the environment first.
	commands, err = Terraform(config, "main", "output", "")

	if err != nil || len(commands) != 2 ||
		!strings.Contains(commands[0].String(), "terraform init -reconfigure") ||
		!strings.Contains(commands[0].String(), "-backend-config=prefix=shop/dev") ||
		!slices.Equal(commands[1].Environment, []string{"TF_DATA_DIR=.terraform/taito-go/dev"}) ||
		commands[1].Inherited != nil || commands[1].Files != nil {
		t.Errorf("output %+v, %v", commands, err)
	}

	// With output, the module reads the file itself.
	module.Render.Output = "scripts/terraform-merged.json.tmp"
	module.ProjectVariables = []string{project.AllVariables}
	config.Deployments.Terraform["main"] = module
	commands, err = Terraform(config, "main", "plan", "1.2.3")

	if err != nil {
		t.Fatal(err)
	}

	if got := arguments(commands[1:]); got != "terraform plan" {
		t.Errorf("plan with render.output: %s", got)
	}

	if file := commands[1].Files[0]; file.Parents != 0 ||
		file.Path != filepath.Join(config.Directory, "scripts", "terraform-merged.json.tmp") {
		t.Errorf("file %+v", file)
	}

	for _, entry := range []string{"TF_VAR_DOMAIN=dev.example.com", "TF_VAR_REPLICAS=3", "TF_VAR_zone=z1"} {
		if !slices.Contains(commands[1].Inherited, entry) {
			t.Errorf("inherited lacks %s", entry)
		}
	}
}

func TestTerraformRenderProblems(t *testing.T) {
	config := variablesProject(t, map[string]string{
		"infra/main.tf":          "",
		"scripts/terraform.yaml": "settings:\n  region: ${REGION}\n",
		"scripts/tag.yaml":       "tag: ${TAITO_IMAGE_TAG}\n",
	})
	module := project.TerraformModule{
		Directory: "infra",
		Render:    &project.TerraformRender{Files: []string{"scripts/terraform.yaml"}},
	}
	config.Deployments.Terraform = map[string]project.TerraformModule{"main": module}

	if _, err := Terraform(config, "main", "plan", ""); err == nil ||
		!strings.Contains(err.Error(), "deployments.terraform.main.render") ||
		!strings.Contains(err.Error(), "refers to REGION") {
		t.Errorf("error %v", err)
	}

	module.Render.Files = []string{"scripts/missing.yaml"}
	config.Deployments.Terraform["main"] = module

	if _, err := Terraform(config, "main", "plan", ""); err == nil ||
		!strings.Contains(err.Error(), "none of the values files exists") {
		t.Errorf("error %v", err)
	}

	// A tag in a rendered file needs --image-tag.
	module.Render.Files = []string{"scripts/tag.yaml"}
	config.Deployments.Terraform["main"] = module

	if _, err := Terraform(config, "main", "plan", ""); err == nil ||
		!strings.Contains(err.Error(), "TAITO_IMAGE_TAG, which is set only with --image-tag") {
		t.Errorf("error %v", err)
	}

	if _, err := Terraform(config, "main", "apply", ""); err == nil ||
		!strings.Contains(err.Error(), "pass --image-tag TAG") {
		t.Errorf("error %v", err)
	}

	if _, err := Terraform(config, "main", "plan", "1.2.3"); err != nil {
		t.Error(err)
	}

	module.Render = nil
	module.SecretVariables = map[string]string{"key": "nope"}
	config.Deployments.Terraform["main"] = module

	if _, err := Terraform(config, "main", "plan", ""); err == nil ||
		!strings.Contains(err.Error(), "deployments.terraform.main.secretVariables.key") {
		t.Errorf("error %v", err)
	}
}

// A destroy deploys no image: without --image-tag the files of the module
// get a placeholder, which the plan shows, and imageTagVariable gets none.
func TestTerraformDestroyNeedsNoImageTag(t *testing.T) {
	config := variablesProject(t, map[string]string{
		"infra/main.tf":    "",
		"scripts/tag.yaml": "tag: ${TAITO_IMAGE_TAG}\n",
	})
	config.Deployments.Terraform = map[string]project.TerraformModule{"main": {
		Directory:        "infra",
		ImageTagVariable: "image_tag",
		Render:           &project.TerraformRender{Files: []string{"scripts/tag.yaml"}},
	}}
	config.Deployments.Workflows = map[string][]project.DeploymentStep{
		"down": {{Terraform: "main", Action: "destroy"}},
	}

	for tag, want := range map[string]string{"": "none", "1.2.3": "1.2.3"} {
		plan, err := Workflow(config, "down", false, tag)

		if err != nil {
			t.Fatalf("tag %q: %v", tag, err)
		}

		for _, command := range plan.Steps[0].Commands {
			if got := string(command.Files[0].Data); !strings.Contains(got, `"tag": "`+want+`"`) {
				t.Errorf("tag %q: rendered %s", tag, got)
			}

			if !slices.Contains(command.Inherited, "TF_VAR_taito_image_tag="+want) {
				t.Errorf("tag %q: inherited %q", tag, command.Inherited)
			}

			shown := slices.Contains(command.Environment, "TAITO_IMAGE_TAG=none")
			hidden := slices.Contains(command.Inherited, "TAITO_IMAGE_TAG="+want)

			if shown != (tag == "") || hidden != (tag != "") {
				t.Errorf("tag %q: environment %q, inherited %q",
					tag, command.Environment, command.Inherited)
			}
		}

		steps := plan.Steps[0].Commands
		passed := slices.Contains(steps[len(steps)-1].Arguments, "-var=image_tag=1.2.3")

		if passed != (tag != "") ||
			strings.Contains(steps[len(steps)-1].String(), "image_tag=none") {
			t.Errorf("tag %q: %s", tag, steps[len(steps)-1])
		}
	}
}

func TestHelmGetsRenderedValues(t *testing.T) {
	config := variablesProject(t, map[string]string{
		"scripts/helm.yaml":     "replicas: ${REPLICAS}\nhost: ${DOMAIN}\nnamespace: ${TAITO_NAMESPACE}\n",
		"scripts/helm-dev.yaml": "debug: true\n",
	})
	config.Deployments.Helm = map[string]project.HelmRelease{
		"app": {
			Name: "shop", Chart: "chart", Values: []string{"static.yaml"},
			Render: &project.HelmRender{
				Files: []string{"scripts/helm.yaml", "scripts/helm-dev.yaml"},
			},
			ImageTagValue: project.ValuePaths{"image.tag"},
		},
	}

	commands, err := HelmUpgrade(config, "app", false, "1.2.3", HelmExtra{})

	if err != nil {
		t.Fatal(err)
	}

	rendered := filepath.Join(
		config.Directory, ".taito", "tmp", "rendered",
		"helm-app-dev.yaml",
	)
	want := "helm --kube-context ctx --namespace shop-dev upgrade --values " +
		filepath.Join(config.Directory, "static.yaml") + " --values " + rendered +
		" --set-string image.tag=1.2.3 shop " + filepath.Join(config.Directory, "chart")

	if got := arguments(commands); got != want {
		t.Errorf("commands:\n%s\nwant:\n%s", got, want)
	}

	file := commands[0].Files[0]

	if string(
		file.Data,
	) != "debug: true\nhost: dev.example.com\nnamespace: shop-dev\nreplicas: 3\n" {
		t.Errorf("rendered values:\n%s", file.Data)
	}

	// The extra files of deploy --values come last, as they are.
	commands, err = HelmUpgrade(
		config, "app", false, "1.2.3", HelmExtra{Values: []string{"/tmp/a.yaml", "/tmp/b.yaml"}},
	)

	if err != nil {
		t.Fatal(err)
	}

	want = strings.Replace(
		want,
		" --set-string",
		" --values /tmp/a.yaml --values /tmp/b.yaml --set-string",
		1,
	)

	if got := arguments(commands); got != want {
		t.Errorf("commands with extra files:\n%s\nwant:\n%s", got, want)
	}

	// Each value of a list gets the tag, and none without a tag.
	release := config.Deployments.Helm["app"]
	release.ImageTagValue = project.ValuePaths{"build.imageTag", "global.build.imageTag"}
	config.Deployments.Helm["app"] = release

	for tag, set := range map[string]string{
		"1.2.3": " --set-string build.imageTag=1.2.3 --set-string global.build.imageTag=1.2.3",
		"":      "",
	} {
		commands, err = HelmUpgrade(config, "app", false, tag, HelmExtra{})

		if err != nil {
			t.Fatal(err)
		}

		want = strings.Replace(
			arguments(commands), " shop "+filepath.Join(config.Directory, "chart"), "", 1,
		)

		if !strings.HasSuffix(want, rendered+set) {
			t.Errorf("tag %q: %s", tag, arguments(commands))
		}
	}
}

func TestWorkflowPassesTheImageTagAsATaitoValue(t *testing.T) {
	config := variablesProject(t, map[string]string{"infra/main.tf": ""})
	config.Compose = &project.Compose{Host: "ssh://deploy@server"}
	config.Deployments = project.Deployments{
		Terraform: map[string]project.TerraformModule{"main": {Directory: "infra"}},
		Workflows: map[string][]project.DeploymentStep{
			"app":    {{Terraform: "main"}, {Compose: "up"}},
			"tasks":  {{Task: "migrate"}},
			"status": {{Terraform: "main", Action: "output"}},
		},
	}

	plan, err := Workflow(config, "app", false, "1.2.3")

	if err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(plan.Steps[0].Commands[1].Inherited, "TF_VAR_taito_image_tag=1.2.3") {
		t.Errorf("terraform inherited %q", plan.Steps[0].Commands[1].Inherited)
	}

	if up := plan.Steps[1].Commands[len(plan.Steps[1].Commands)-1]; !slices.Contains(
		up.Environment,
		"TAITO_IMAGE_TAG=1.2.3",
	) {
		t.Errorf("compose environment %q", up.Environment)
	}

	if _, err := Workflow(config, "tasks", false, "1.2.3"); err != nil {
		t.Errorf("a workflow of tasks takes an image tag: %v", err)
	}

	if _, err := Workflow(config, "status", false, "1.2.3"); err == nil ||
		!strings.Contains(err.Error(), "no step of the workflow takes an image tag") {
		t.Errorf("error %v", err)
	}
}
