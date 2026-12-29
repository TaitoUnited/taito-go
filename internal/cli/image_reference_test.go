package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const referenceConfig = `version: 1
variables:
  IMAGE_REGISTRY: registry.example.com/shop
images:
  server:
    repository: ${var.IMAGE_REGISTRY}/server
    bakeFile: docker-bake.hcl
    bakeTarget: server
    promote:
      from: ${image.repository}:${image.tag}-untested
      to: ${image.repository}:${image.tag}
  client:
    repository: ${var.IMAGE_REGISTRY}/client
    promote:
      from: ${image.repository}:${image.tag}-untested
      to: ${image.repository}:${image.tag}
  fixed:
    promote:
      from: registry.example.com/shop/fixed:tested
      to: registry.example.com/shop/fixed:prod
environments:
  dev: {}
`

const referenceBakeFile = `variable "IMAGE_REGISTRY" {}
variable "TAITO_IMAGE_SERVER" {}

group "server" {
  targets = ["runtime", "builder"]
}
`

const inspect = "docker buildx imagetools inspect "

// invokeImage runs taito in a project with referenceConfig, after prepare
// has set the answers of the registry.
func invokeImage(t *testing.T, prepare func(*processtest.Runner), args ...string) result {
	t.Helper()

	pause := imageRetryPause
	imageRetryPause = time.Millisecond

	t.Cleanup(func() { imageRetryPause = pause })

	directory := t.TempDir()
	files := map[string]string{"taito.yaml": referenceConfig, "docker-bake.hcl": referenceBakeFile}

	for name, content := range files {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}

	if prepare != nil {
		prepare(runner)
	}

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

func missing(runner *processtest.Runner, reference string) {
	runner.On("docker", "buildx", "imagetools", "inspect", reference).
		Fails(1, "ERROR: "+reference+": not found\n")
}

func TestImageExistsTellsMissingFromFailed(t *testing.T) {
	const reference = "registry.example.com/shop/server:abc"

	found := invokeImage(t, nil, "image", "exists", "--image-tag", "abc", "server")

	if found.err != nil || !strings.Contains(found.stdout, reference+" exists.") {
		t.Fatalf("found: %v\n%s", found.err, found.stdout)
	}

	absent := invokeImage(t, func(runner *processtest.Runner) { missing(runner, reference) },
		"image", "exists", "--image-tag", "abc", "server")

	if exitCode(absent.err) != 1 || !strings.Contains(absent.stdout, "does not exist") ||
		len(absent.runner.Calls) != 1 {
		t.Fatalf("absent: %v\n%s\n%v", absent.err, absent.stdout, absent.runner.Lines())
	}

	// A registry that refuses is asked three times and is never a missing image.
	refused := invokeImage(t, func(runner *processtest.Runner) {
		runner.On("docker", "buildx", "imagetools", "inspect", reference).
			Fails(1, "ERROR: unexpected status: 403 Forbidden: repository not found\n")
	}, "image", "exists", "--image-tag", "abc", "server")

	if exitCode(refused.err) != imageUnknownStatus || refused.stdout != "" ||
		len(refused.runner.Calls) != imageAttempts ||
		!strings.Contains(refused.stderr, "ask the registry") {
		t.Fatalf("refused: %v\n%s\n%v", refused.err, refused.stdout, refused.runner.Lines())
	}

	// What keeps the registry from being asked is never a missing image.
	for _, args := range [][]string{
		{"image", "exists", "server"},
		{"image", "exists", "--image-tag", "abc", "fixed"},
		{"image", "exists", "--image-tag", "abc", "nosuch"},
	} {
		out := invokeImage(t, nil, args...)

		if exitCode(out.err) != imageUnknownStatus || len(out.runner.Calls) != 0 {
			t.Fatalf("%v: %v", args, out.err)
		}
	}
}

func TestImageBakeSkipsAnImageThatExists(t *testing.T) {
	const reference = "registry.example.com/shop/server:abc"

	args := []string{"image", "bake", "--image-tag", "abc", "--push", "--unless-exists", "server"}
	skipped := invokeImage(t, nil, args...)

	if skipped.err != nil || len(skipped.runner.Calls) != 1 ||
		!strings.Contains(skipped.stderr, "Built nothing") {
		t.Fatalf("skipped: %v\n%s\n%v", skipped.err, skipped.stderr, skipped.runner.Lines())
	}

	built := invokeImage(
		t,
		func(runner *processtest.Runner) { missing(runner, reference) },
		args...)

	if built.err != nil || len(built.runner.Calls) != 2 {
		t.Fatalf("built: %v\n%v", built.err, built.runner.Lines())
	}

	bake := built.runner.Calls[1]
	line := strings.Join(bake.Arguments, " ")

	// The Bake file gets the project variables and the reference of the image.
	if !strings.HasSuffix(line, "--push server") ||
		!slices.Contains(bake.Inherited, "IMAGE_REGISTRY=registry.example.com/shop") ||
		!slices.Contains(bake.Inherited, "TAITO_IMAGE_SERVER="+reference) ||
		!slices.Contains(
			bake.Inherited,
			"TAITO_IMAGE_CLIENT=registry.example.com/shop/client:abc",
		) {
		t.Fatalf("bake: %s\n%v", line, bake.Inherited)
	}

	plan := invokeImage(t, nil, append([]string{"--plan"}, args...)...)

	if plan.err != nil || len(plan.runner.Calls) != 0 ||
		!strings.Contains(plan.stdout, inspect+reference) ||
		!strings.Contains(plan.stdout, "buildx bake") {
		t.Fatalf("plan: %v\n%s", plan.err, plan.stdout)
	}
}

func TestImagePromoteUsesTheTagOfTheRun(t *testing.T) {
	const (
		server = "registry.example.com/shop/server:abc"
		client = "registry.example.com/shop/client:abc"
	)

	all := invokeImage(t, func(runner *processtest.Runner) {
		missing(runner, client)
		missing(runner, "registry.example.com/shop/fixed:prod")
	}, "image", "promote", "--env", "dev", "--image-tag", "abc", "--all", "--unless-exists")

	if all.err != nil {
		t.Fatalf("all: %v\n%s", all.err, all.stderr)
	}

	lines := strings.Join(all.runner.Lines(), "\n")

	if !strings.Contains(
		lines,
		"imagetools create --prefer-index=false --tag "+client+" "+client+"-untested",
	) {
		t.Fatalf("the client image was not promoted:\n%s", lines)
	}

	// A promotion with fixed references is not that of the tag.
	if strings.Contains(lines, "shop/fixed") || !strings.Contains(all.stderr, "Left out fixed") {
		t.Fatalf("fixed was promoted with the tag:\n%s\n%s", lines, all.stderr)
	}

	fixed := invokeImage(t, nil, "image", "promote", "--env", "dev", "fixed")

	if fixed.err != nil || len(fixed.runner.Calls) != 1 ||
		!strings.Contains(
			fixed.runner.Lines()[0],
			"shop/fixed:prod registry.example.com/shop/fixed:tested",
		) {
		t.Fatalf("fixed: %v\n%v", fixed.err, fixed.runner.Lines())
	}

	// The server image exists, so it is left as it is.
	if strings.Contains(lines, "create --prefer-index=false --tag "+server) ||
		!strings.Contains(all.stderr, "Left "+server+" as it is") {
		t.Fatalf("server was promoted:\n%s\n%s", lines, all.stderr)
	}

	one := invokeImage(t, nil, "image", "promote", "--env", "dev", "--image-tag", "abc", "server")

	if one.err != nil || len(one.runner.Calls) != 1 ||
		!strings.Contains(
			one.runner.Lines()[0],
			"create --prefer-index=false --tag "+server+" "+server+"-untested",
		) {
		t.Fatalf("one: %v\n%v", one.err, one.runner.Lines())
	}

	for name, args := range map[string][]string{
		"no tag":          {"image", "promote", "--env", "dev", "server"},
		"no target":       {"image", "promote", "--env", "dev"},
		"target and all":  {"image", "promote", "--env", "dev", "--all", "fixed"},
		"tag without use": {"image", "promote", "--env", "dev", "--image-tag", "abc", "fixed"},
	} {
		if out := invokeImage(t, nil, args...); out.err == nil || len(out.runner.Calls) != 0 {
			t.Fatalf("%s: %v", name, out.err)
		}
	}
}

func TestImageMissingIsOnlyTheAnswerOfTheRegistry(t *testing.T) {
	const reference = "registry.example.com/shop/server:abc"

	for output, want := range map[string]bool{
		"ERROR: " + reference + ": not found":                                                                   true,
		"ERROR: failed to resolve " + reference + ": MANIFEST_UNKNOWN: manifest unknown":                        true,
		"ERROR: " + reference + ": pull access denied, repository does not exist":                               false,
		"ERROR: unexpected status: 403 Forbidden: repository " + reference + " not found":                       false,
		`error getting credentials - err: exec: "docker-credential-gcloud": executable file not found in $PATH`: false,
		"ERROR: failed to fetch oauth token: unexpected status: 404 Not Found":                                  false,
		"sh: docker: command not found":                                                                         false,
		"dial tcp: lookup proxy.internal: host not found":                                                       false,
		"": false,
	} {
		if got := imageMissing(output, reference); got != want {
			t.Errorf("imageMissing(%q) = %v", output, got)
		}
	}
}

func TestRegistryErrorsStopBakeAndPromote(t *testing.T) {
	refuse := func(runner *processtest.Runner) {
		runner.On("docker", "buildx", "imagetools", "inspect").
			Fails(1, "ERROR: 503 Service Unavailable\n")
	}

	for name, args := range map[string][]string{
		"bake":    {"image", "bake", "--image-tag", "abc", "--unless-exists", "server"},
		"promote": {"image", "promote", "--env", "dev", "--image-tag", "abc", "--all", "--unless-exists"},
	} {
		out := invokeImage(t, refuse, args...)

		if out.err == nil || len(out.runner.Calls) != imageAttempts {
			t.Fatalf("%s: %v\n%v", name, out.err, out.runner.Lines())
		}
	}

	plan := invokeImage(
		t,
		refuse,
		"image",
		"promote",
		"--env",
		"dev",
		"--image-tag",
		"abc",
		"--all",
		"--unless-exists",
		"--plan",
	)

	if plan.err != nil || len(plan.runner.Calls) != 0 {
		t.Fatalf("plan: %v\n%v", plan.err, plan.runner.Lines())
	}

	for name, args := range map[string][]string{
		"no tag":        {"image", "bake", "--unless-exists", "server"},
		"no repository": {"image", "bake", "--image-tag", "abc", "--unless-exists", "fixed"},
	} {
		if out := invokeImage(t, nil, args...); out.err == nil || len(out.runner.Calls) != 0 {
			t.Fatalf("%s: %v", name, out.err)
		}
	}
}
