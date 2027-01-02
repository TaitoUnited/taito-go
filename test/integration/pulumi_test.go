//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// pulumiImage has the Pulumi CLI and Node.js. The taito-tools image has
// neither, so these cases always run from it.
const pulumiImage = "pulumi/pulumi-nodejs:3.283.0"

// The program uses no provider and no cloud: a component is a resource of
// the program itself.
const pulumiProgram = `const pulumi = require('@pulumi/pulumi');

class Bucket extends pulumi.ComponentResource {
  constructor(name, args) {
    super('acme:storage:Bucket', name, {}, {});
    this.registerOutputs({ public: args.public });
  }
}

const tag = process.env.TAITO_IMAGE_TAG;

if (!tag) {
  throw new Error('TAITO_IMAGE_TAG is not set');
}

new Bucket('files', { public: process.env.ACME_PUBLIC === 'true' });

exports.stack = pulumi.getStack();
exports.imageTag = tag;
exports.token = pulumi.secret('keep-out');
`

const pulumiPolicies = `const { PolicyPack } = require('@pulumi/policy');

new PolicyPack('acme', {
  policies: [
    {
      name: 'no-public-bucket',
      description: 'A bucket is not public.',
      enforcementLevel: 'mandatory',
      validateStack: (args, reportViolation) => {
        for (const resource of args.resources) {
          if (resource.type === 'acme:storage:Bucket' && resource.props.public === true) {
            reportViolation('the bucket ' + resource.name + ' is public');
          }
        }
      },
    },
  ],
});
`

// pulumiVariables are the variables of taito that the pulumi of the test
// gets. PULUMI_OPTION_TARGET is among them, so that only taito keeps it
// from Pulumi.
var pulumiVariables = []string{
	"PULUMI_BACKEND_URL", "PULUMI_CONFIG_PASSPHRASE", "PULUMI_SKIP_UPDATE_CHECK",
	"PULUMI_OPTION_TARGET", "PULUMI_OPTION_STACK", "TAITO_IMAGE_TAG", "ACME_PUBLIC",
}

// pulumiTool puts pulumi on the PATH of taito, and installs the npm
// dependencies of the programs, as the workflow of a project does before
// it calls taito.
func (p *project) pulumiTool() {
	p.t.Helper()

	docker, err := exec.LookPath("docker")

	if err != nil {
		p.t.Fatal(err)
	}

	var pass strings.Builder

	for _, variable := range pulumiVariables {
		pass.WriteString(" --env " + variable)
	}

	run := fmt.Sprintf(
		`%q run --rm --interactive --user "$(id -u):$(id -g)" --env HOME=/tmp --env USER=taito --env PULUMI_HOME=/tmp/.pulumi --env npm_config_cache=/tmp/npm `+
			`--volume %q:%q --workdir "$PWD"%s`,
		docker,
		p.root,
		p.root,
		pass.String(),
	)
	script := fmt.Sprintf("#!/bin/sh\nexec %s --entrypoint pulumi %s \"$@\"\n", run, pulumiImage)

	if err := os.WriteFile(filepath.Join(p.tools, "pulumi"), []byte(script), 0o755); err != nil {
		p.t.Fatal(err)
	}

	install := exec.Command(
		"sh", "-c",
		run+" --entrypoint npm "+pulumiImage+" install --no-audit --no-fund --loglevel=error",
	)
	install.Dir = filepath.Join(p.root, "infra")

	if out, err := install.CombinedOutput(); err != nil {
		p.t.Fatalf("npm install: %v\n%s", err, out)
	}
}

func TestPulumiDeployments(t *testing.T) {
	t.Parallel()

	p := newProject(t, "")
	p.write("taito.yaml", `version: 1
name: acme
deployments:
  pulumi:
    app:
      directory: infra/app
      policyPacks: [./infra/policies]
  workflows:
    app:
      - pulumi: app
    inspect:
      - pulumi: app
        action: output
    teardown:
      - pulumi: app
        action: destroy
  lifecycle:
    output: inspect
    destroy: teardown
environments:
  dev:
    deployments:
      pulumi:
        app:
          backend: file://`+p.root+`/state
  pr-*:
    extends: dev
    deployments:
      pulumi:
        app:
          configFile: Pulumi.dev.yaml
          createStack: true
`)
	p.write("state/.keep", "")
	p.write("infra/package.json", `{"name": "acme-infra", "private": true, `+
		`"dependencies": {"@pulumi/pulumi": "^3.0.0", "@pulumi/policy": "^1.0.0"}}`+"\n")
	p.write("infra/app/Pulumi.yaml", "name: acme-app\nruntime: nodejs\nmain: index.js\n")
	p.write("infra/app/index.js", pulumiProgram)
	p.write(
		"infra/policies/PulumiPolicy.yaml",
		"description: The rules of acme\nruntime: nodejs\nmain: index.js\n",
	)
	p.write(
		"infra/policies/package.json",
		`{"name": "acme-policies", "version": "1.0.0", "main": "index.js"}`+"\n",
	)
	p.write("infra/policies/index.js", pulumiPolicies)
	p.pulumiTool()

	p.setenv("PULUMI_CONFIG_PASSPHRASE", "integration")
	p.setenv("PULUMI_SKIP_UPDATE_CHECK", "1")
	// What a shell may have left: taito hides them from Pulumi. The target
	// would leave every resource out of an update, the stack does not
	// exist, and the tag is not that of the deployment.
	p.setenv("PULUMI_OPTION_TARGET", "urn:pulumi:dev::acme-app::acme:storage:Bucket::none")
	p.setenv("PULUMI_OPTION_STACK", "another")
	p.setenv("PULUMI_BACKEND_URL", "file:///nowhere")
	p.setenv("TAITO_IMAGE_TAG", "left-in-the-shell")

	// outputs returns the outputs of the stack of env as taito prints
	// them with --output json.
	outputs := func(env string) (string, map[string]any) {
		t.Helper()

		text := p.ok("", "environment", "output", "--env", env, "--output", "json")

		var results struct {
			Steps []struct {
				Pulumi, Action string
				Result         map[string]any
			}
		}

		if err := json.Unmarshal([]byte(text), &results); err != nil || len(results.Steps) != 1 ||
			results.Steps[0].Pulumi != "app" || results.Steps[0].Action != "output" {
			t.Fatalf("environment output --output json: %v\n%s", err, text)
		}

		return text, results.Steps[0].Result
	}

	stackFile := func(stack string) string {
		return filepath.Join(p.root, "state", ".pulumi", "stacks", "acme-app", stack+".json")
	}

	t.Run("an update needs --yes without a terminal", func(t *testing.T) {
		out := p.taito("", "deploy", "--env", "dev", "--image-tag", "v1", "app")

		if out.code != 2 || !strings.Contains(out.stderr, "pass --yes") {
			t.Fatalf("exit status %d: %s", out.code, out.stderr)
		}

		if _, err := os.Stat(stackFile("dev")); err == nil {
			t.Fatal("the refused update created the stack")
		}
	})

	t.Run("deploy", func(t *testing.T) {
		// A person creates the stack of dev, whose settings file is in Git.
		create := exec.Command(
			filepath.Join(p.tools, "pulumi"),
			"stack", "init", "dev", "--secrets-provider", "passphrase", "--non-interactive",
		)
		create.Dir = filepath.Join(p.root, "infra", "app")
		create.Env = append(
			os.Environ(),
			"PULUMI_BACKEND_URL=file://"+p.root+"/state",
			"PULUMI_CONFIG_PASSPHRASE=integration",
			"PULUMI_SKIP_UPDATE_CHECK=1",
		)

		if out, err := create.CombinedOutput(); err != nil {
			t.Fatalf("pulumi stack init: %v\n%s", err, out)
		}

		out := p.ok("", "deploy", "--env", "dev", "--image-tag", "v1", "--yes", "app")

		if !strings.Contains(out, "acme@v1.0.0") {
			t.Fatalf("the update did not check the policy pack:\n%s", out)
		}

		document, result := outputs("dev")

		if result["imageTag"] != "v1" || result["stack"] != "dev" {
			t.Errorf("outputs: %s", document)
		}

		if _, found := result["token"]; found || strings.Contains(document, "keep-out") {
			t.Errorf("the secret output is not hidden: %s", document)
		}

		if text := p.ok(
			"",
			"pulumi",
			"stack",
			"output",
			"--env",
			"dev",
			"app",
		); !strings.Contains(
			text,
			"[secret]",
		) ||
			strings.Contains(text, "keep-out") {
			t.Errorf("stack output: %s", text)
		}
	})

	t.Run("a broken rule stops the deployment", func(t *testing.T) {
		environment := slices.Clone(p.environment)

		defer func() { p.environment = environment }()

		p.setenv("ACME_PUBLIC", "true")

		for _, args := range [][]string{
			{"deploy", "--env", "dev", "--image-tag", "v2", "--yes", "app"},
			{"deploy", "--env", "dev", "--image-tag", "v2", "--dry-run", "app"},
			{"pulumi", "stack", "up", "--env", "dev", "--image-tag", "v2", "--yes", "app"},
			{"pulumi", "stack", "preview", "--env", "dev", "--image-tag", "v2", "app"},
		} {
			out := p.taito("", args...)

			if out.code == 0 || !strings.Contains(out.stdout+out.stderr, "no-public-bucket") {
				t.Errorf("%v: exit status %d\n%s\n%s", args, out.code, out.stdout, out.stderr)
			}
		}

		if document, result := outputs("dev"); result["imageTag"] != "v1" {
			t.Errorf("the refused update changed the stack: %s", document)
		}
	})

	t.Run("a missing policy pack stops the deployment", func(t *testing.T) {
		pack, aside := filepath.Join(
			p.root,
			"infra",
			"policies",
		), filepath.Join(
			p.root,
			"infra",
			"aside",
		)

		if err := os.Rename(pack, aside); err != nil {
			t.Fatal(err)
		}

		defer func() {
			if err := os.Rename(aside, pack); err != nil {
				t.Fatal(err)
			}
		}()

		out := p.taito("", "deploy", "--env", "dev", "--image-tag", "v2", "--yes", "app")

		if out.code == 0 ||
			!strings.Contains(out.stderr, "policy pack ./infra/policies is not there") {
			t.Fatalf("exit status %d: %s", out.code, out.stderr)
		}

		if document, result := outputs("dev"); result["imageTag"] != "v1" {
			t.Errorf("the update ran without the policy pack: %s", document)
		}
	})

	t.Run("a dry run changes nothing", func(t *testing.T) {
		out := p.ok("", "deploy", "--env", "dev", "--image-tag", "v2", "--dry-run", "app")

		if !strings.Contains(out, "v2") {
			t.Errorf("the preview does not show the change:\n%s", out)
		}

		if document, result := outputs("dev"); result["imageTag"] != "v1" {
			t.Errorf("the dry run changed the stack: %s", document)
		}
	})

	t.Run("a pull request environment comes and goes", func(t *testing.T) {
		own := filepath.Join(p.root, "infra", "app", "Pulumi.pr-7.yaml")
		shared := p.read("infra/app/Pulumi.dev.yaml")

		p.ok("", "deploy", "--env", "pr-7", "--image-tag", "v3", "--yes", "app")

		if document, result := outputs(
			"pr-7",
		); result["imageTag"] != "v3" ||
			result["stack"] != "pr-7" {
			t.Errorf("outputs of pr-7: %s", document)
		}

		if _, err := os.Stat(own); err == nil {
			t.Error("the settings file of the stack of the pull request was left behind")
		}

		// The stack of dev is as it was.
		if document, result := outputs("dev"); result["imageTag"] != "v1" {
			t.Errorf("the deployment of pr-7 changed dev: %s", document)
		}

		// A second deployment finds the stack.
		p.ok("", "deploy", "--env", "pr-7", "--image-tag", "v4", "--yes", "app")

		// The stack is how the environment is found.
		if list := p.ok("", "environment", "list"); !strings.Contains(list, "pr-7") ||
			!strings.Contains(list, "Pulumi stack of app") {
			t.Errorf("environment list: %s", list)
		}

		p.ok("", "environment", "destroy", "--env", "pr-7", "--yes")

		if list := p.ok("", "environment", "list"); strings.Contains(list, "pr-7") {
			t.Errorf("environment list after the destroy: %s", list)
		}

		if _, err := os.Stat(stackFile("pr-7")); err == nil {
			t.Error("the stack of the pull request was not removed")
		}

		if p.read("infra/app/Pulumi.dev.yaml") != shared {
			t.Error("the settings file of dev changed")
		}

		// A preview of a destroy creates no stack and removes none.
		p.taito(
			"",
			"pulumi",
			"stack",
			"destroy",
			"--env",
			"pr-9",
			"--yes",
			"app",
			"--",
			"--preview-only",
		)

		if _, err := os.Stat(stackFile("pr-9")); err == nil {
			t.Error("the preview of a destroy created a stack")
		}

		// An environment that was never deployed is destroyed the same way.
		p.ok("", "environment", "destroy", "--env", "pr-8", "--yes")

		if _, err := os.Stat(stackFile("dev")); err != nil {
			t.Errorf("the stack of dev is gone: %v", err)
		}
	})
}
