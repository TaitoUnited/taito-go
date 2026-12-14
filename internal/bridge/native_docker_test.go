package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const dockerRegistry = "registry.example.com/acme-chat"

// dockerProject is a project with the server container and the client
// static content in CI/CD mode, in an empty directory. Docker reports the
// images of registry as missing from the registry and from the local
// daemon, like the mocks of the Bats suite.
func dockerProject(
	t *testing.T,
	env map[string]string,
	args ...string,
) (nativeStep, *bytes.Buffer, *processtest.Runner) {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())

	for _, directory := range []string{"server", "client"} {
		if err := os.Mkdir(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	values := map[string]string{
		"taito_project":                     "acme-chat",
		"taito_project_path":                ".",
		"taito_container_registry":          dockerRegistry,
		"taito_container_registry_provider": "gcp",
		"taito_target_env":                  "dev",
		"taito_env":                         "dev",
		"taito_targets":                     "server client",
		"taito_containers":                  "server",
		"taito_static_contents":             "client",
		"taito_target":                      "server",
		"taito_mode":                        "ci",
		"ci_exec_build":                     "true",
		"ci_exec_test":                      "true",
		"taito_host":                        "host.example.com",
		"taito_vc_repository":               "chat",
	}
	maps.Copy(values, env)

	step, output, runner := testStep(t, values, args...)
	step.state = newChainState()

	runner.On("docker", "manifest", "inspect").Fails(1, "no such manifest")
	runner.On("docker", "image", "inspect").Fails(1, "No such image")

	return step, output, runner
}

// dockerHas makes docker find reference with the inspect command, such as
// manifest inspect for the registry.
func dockerHas(runner *processtest.Runner, command, reference string) {
	runner.Responses = slices.Insert(
		runner.Responses,
		0,
		&processtest.Response{Prefix: []string{"docker", command, "inspect", reference}},
	)
}

func runDockerStep(step nativeStep, command string) error {
	for _, added := range dockerSteps() {
		if added.command == command {
			return added.step.Run(step)
		}
	}

	panic("no docker step " + command)
}

const serverBuildArgs = "--build-arg BUILD_TARGET=server --build-arg BUILD_VERSION=UNKNOWN --build-arg BUILD_IMAGE_TAG=abc123 --build-arg BUILD_STATIC_ASSETS_LOCATION="

// inlineBuilds are the builder and runtime builds of the two-step mode for
// the abc123 tag, with the latest images as the cache when cache is set.
func inlineBuilds(prefix, local, dockerfile, context, stage, args string, cache bool) []string {
	builderCache, runtimeCache, target := "", "", ""

	if cache {
		builderCache = " --cache-from " + prefix + "-builder:latest"
		runtimeCache = builderCache + " --cache-from " + prefix + ":latest"
	}

	if stage != "" {
		target = " --target " + stage
	}

	build := "docker buildx build --load --build-arg BUILDKIT_INLINE_CACHE=1"

	return []string{
		build + " --target builder -f " + dockerfile + " " + args + builderCache + " --tag " + prefix + "-builder:latest --tag " + prefix +
			"-builder:abc123 --tag " + local + "-builder:latest --tag " + local + "-builder:abc123 --tag " + local + "-tester:latest " + context,
		build + target + " -f " + dockerfile + runtimeCache + " " + args + " --tag " + prefix + ":abc123 --tag " + prefix +
			":abc123-untested --tag " + prefix + ":latest " + context,
	}
}

func serverBuilds(cache bool) []string {
	return inlineBuilds(
		dockerRegistry+"/server",
		"acme-chat-server",
		"./server/Dockerfile",
		"./server",
		"",
		serverBuildArgs,
		cache,
	)
}

func TestDockerStepsRunTheBatsCases(t *testing.T) {
	const (
		R      = dockerRegistry
		other  = "other.example.com/images"
		server = R + "/server"
	)

	clientArgs := strings.ReplaceAll(serverBuildArgs, "TARGET=server", "TARGET=client")
	clientBuilds := func(cache bool) []string {
		return inlineBuilds(
			R+"/client",
			"acme-chat-client",
			"./client/Dockerfile",
			"./client",
			"",
			clientArgs,
			cache,
		)
	}
	noCache := map[string]string{"taito_ci_pull_docker_cache": "false"}

	for _, test := range []struct {
		name     string
		command  string
		env      map[string]string
		args     []string
		files    []string
		existing string
		// images are in the local Docker daemon only.
		images []string
		want   []string
	}{
		{
			name: "prepare builds with the inline cache and pushes the untested, builder and latest images", command: "artifact-prepare",
			args: []string{"abc123", "", "false"},
			want: slices.Concat([]string{"docker manifest inspect " + server + ":abc123", "docker pull " + server + "-builder:latest", "docker pull " + server + ":latest"},
				serverBuilds(true), []string{"docker push " + server + ":abc123-untested", "docker push " + server + "-builder:latest", "docker push " + server + ":latest"}),
		},
		{
			name: "prepare without the docker cache does not pull or push the latest images", command: "artifact-prepare", env: noCache,
			args: []string{"abc123", "", "false"},
			want: slices.Concat([]string{"docker manifest inspect " + server + ":abc123"}, serverBuilds(false), []string{"docker push " + server + ":abc123-untested"}),
		},
		{
			name: "prepare uses the docker target, build context, service directory, Dockerfile and image path", command: "artifact-prepare",
			env:  map[string]string{"taito_ci_pull_docker_cache": "false", "taito_static_assets_location": "https://cdn.example.com"},
			args: []string{"abc123", "production", "false", ".", "./services/server", "Dockerfile.prod", other},
			want: slices.Concat([]string{"docker manifest inspect " + other + "/server:abc123"},
				inlineBuilds(other+"/server", "acme-chat-server", "./services/server/Dockerfile.prod", ".", "production",
					strings.ReplaceAll(serverBuildArgs, "LOCATION=", "LOCATION=https://cdn.example.com"), false),
				[]string{"docker push " + other + "/server:abc123-untested"}),
		},
		{
			name: "prepare prefers Dockerfile.build", command: "artifact-prepare", env: noCache, args: []string{"abc123", "", "false"},
			files: []string{"server/Dockerfile.build"},
			want: slices.Concat([]string{"docker manifest inspect " + server + ":abc123"},
				inlineBuilds(server, "acme-chat-server", "./server/Dockerfile.build", "./server", "", serverBuildArgs, false),
				[]string{"docker push " + server + ":abc123-untested"}),
		},
		{
			name: "prepare pulls the existing image and builder instead of building", command: "artifact-prepare", args: []string{"abc123", "", "false"},
			existing: server + ":abc123",
			want: []string{
				"docker manifest inspect " + server + ":abc123", "docker pull " + server + ":abc123", "docker pull " + server + "-builder:latest",
				"docker image tag " + server + "-builder:latest acme-chat-server-builder:latest",
				"docker image tag " + server + "-builder:latest acme-chat-server-tester:latest",
				"docker image tag " + server + "-builder:latest " + server + "-builder:abc123",
				"docker image tag " + server + "-builder:latest acme-chat-server-builder:abc123",
			},
		},
		{
			name: "prepare skips pulling when build and tests are disabled and the image exists", command: "artifact-prepare",
			env: map[string]string{"ci_exec_build": "false", "ci_exec_test": "false"}, args: []string{"abc123", "", "false"}, existing: server + ":abc123",
			want: []string{"docker manifest inspect " + server + ":abc123"},
		},
		{
			name: "prepare tags and pushes the semantic version", command: "artifact-prepare", env: noCache, args: []string{"abc123", "", "false"},
			files: []string{"taitoflag_version"}, images: []string{server + ":abc123-untested"},
			want: slices.Concat([]string{"docker manifest inspect " + server + ":abc123"}, serverBuilds(false), []string{
				"docker push " + server + ":abc123-untested", "docker image inspect " + server + ":abc123-untested",
				"docker image tag " + server + ":abc123-untested " + server + ":1.2.3", "docker push " + server + ":1.2.3",
			}),
		},
		{
			name: "push pulls the existing image that it tags with the semantic version", command: "artifact-push", args: []string{"abc123"},
			files: []string{"taitoflag_images_exist", "taitoflag_version"},
			want: []string{
				"docker image inspect " + server + ":abc123", "docker pull " + server + ":abc123",
				"docker image tag " + server + ":abc123 " + server + ":1.2.3", "docker push " + server + ":1.2.3",
			},
		},
		{
			name: "prepare skips the push and packaging of static content without a Dockerfile", command: "artifact-prepare",
			env: map[string]string{"taito_target": "client", "taito_ci_cache_all_targets_with_docker": "true"}, args: []string{"abc123", "", "false"},
		},
		{
			name: "push skips static content without a Dockerfile", command: "artifact-push",
			env: map[string]string{"taito_target": "client", "taito_ci_cache_all_targets_with_docker": "true"}, args: []string{"abc123"},
		},
		{
			name: "release has nothing to release for static content", command: "artifact-release",
			env: map[string]string{"taito_target": "client"}, args: []string{"abc123"},
		},
		{
			name: "prepare builds and packages static content without pushing", command: "artifact-prepare",
			env: map[string]string{"taito_target": "client", "taito_ci_pull_docker_cache": "false"}, args: []string{"abc123", "", "false"},
			files: []string{"client/Dockerfile"},
			want: slices.Concat([]string{"docker manifest inspect " + R + "/client:abc123"}, clientBuilds(false), []string{
				"docker run --user 0:0 -v PWD/tmp/client:/tmp/client --entrypoint /bin/sh " + R + "/client:abc123-untested -c 'rm -rf /tmp/client/service && cp -r /service /tmp/client'",
				"ls -laF",
			}),
		},
		{
			name: "prepare pushes only the builder of static content when caching all targets", command: "artifact-prepare",
			env: map[string]string{"taito_target": "client", "taito_ci_cache_all_targets_with_docker": "true"}, args: []string{"abc123", "", "false"},
			files: []string{"client/Dockerfile"},
			want: slices.Concat([]string{"docker manifest inspect " + R + "/client:abc123", "docker pull " + R + "/client-builder:latest",
				"docker pull " + R + "/client:latest"}, clientBuilds(true), []string{
				"docker push " + R + "/client-builder:latest", "docker push " + R + "/client:latest",
				"docker run --user 0:0 -v PWD/tmp/client:/tmp/client --entrypoint /bin/sh " + R + "/client:abc123-untested -c 'rm -rf /tmp/client/service && cp -r /service /tmp/client'",
				"ls -laF",
			}),
		},
		{
			name: "prepare does not push when CI/CD has no environment", command: "artifact-prepare",
			env: map[string]string{"taito_ci_pull_docker_cache": "false", "taito_ci_no_env": "true"}, args: []string{"abc123", "", "false"},
			want: slices.Concat([]string{"docker manifest inspect " + server + ":abc123"}, serverBuilds(false)),
		},
		{
			name: "prepare of the target . uses the registry path without a suffix", command: "artifact-prepare",
			env:  map[string]string{"taito_target": ".", "taito_targets": ". client", "taito_containers": ".", "taito_ci_pull_docker_cache": "false"},
			args: []string{"abc123", "", "false"},
			want: slices.Concat([]string{"docker manifest inspect " + R + ":abc123"},
				inlineBuilds(R, "acme-chat-.", "././Dockerfile", "./.", "", strings.ReplaceAll(serverBuildArgs, "TARGET=server", "TARGET=."), false),
				[]string{"docker push " + R + ":abc123-untested"}),
		},
		{
			name: "build with the legacy parameters builds without pushing", command: "artifact-build", env: noCache,
			args: []string{"abc123", "./src", "./services/server"},
			want: slices.Concat([]string{"docker manifest inspect " + server + ":abc123"},
				inlineBuilds(server, "acme-chat-server", "./services/server/Dockerfile", "./src", "", serverBuildArgs, false)),
		},
		{
			name: "build saves the images to files", command: "artifact-build",
			env: map[string]string{"taito_ci_pull_docker_cache": "false", "taito_docker_new_params": "true"}, args: []string{"abc123", "", "true"},
			want: slices.Concat([]string{"docker manifest inspect " + server + ":abc123"}, serverBuilds(false), []string{
				"docker save --output server-tester.docker acme-chat-server-tester:latest", "docker save --output server.docker " + server + ":abc123",
			}),
		},
		{
			name: "push with the legacy parameters pushes to the image path", command: "artifact-push", args: []string{"abc123", other},
			want: []string{"docker push " + other + "/server:abc123-untested", "docker push " + other + "/server-builder:latest", "docker push " + other + "/server:latest"},
		},
		{
			name: "push skips pushing when the images exist", command: "artifact-push", args: []string{"abc123"}, files: []string{"taitoflag_images_exist"},
		},
		{
			name: "release pushes the final tag", command: "artifact-release", args: []string{"abc123"},
			want: []string{"docker push " + server + ":abc123"},
		},
		{
			name: "release loads the saved image before pushing", command: "artifact-release", args: []string{"abc123", other}, files: []string{"server.docker"},
			want: []string{"docker load --input server.docker", "docker push " + other + "/server:abc123"},
		},
		{
			name: "release skips when the images exist", command: "artifact-release", args: []string{"abc123"}, files: []string{"taitoflag_images_exist"},
		},
		{
			name: "release promotes the untested tag of a Bake build in the registry", command: "artifact-release",
			env: map[string]string{"taito_docker_build_mode": "bake"}, args: []string{"abc123"},
			want: []string{"docker image inspect " + server + ":abc123", "docker buildx imagetools create --tag " + server + ":abc123 " + server + ":abc123-untested"},
		},
		{
			name: "release pushes a Bake image that a load-only build left locally", command: "artifact-release",
			env: map[string]string{"taito_docker_build_mode": "bake"}, args: []string{"abc123"}, existing: server + ":abc123",
			want: []string{"docker image inspect " + server + ":abc123", "docker push " + server + ":abc123"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			step, output, runner := dockerProject(t, test.env, test.args...)

			for _, file := range test.files {
				writeFile(t, file, map[string]string{"taitoflag_version": "1.2.3\n"}[file], 0o644)
			}

			if test.existing != "" {
				dockerHas(runner, "manifest", test.existing)
				dockerHas(runner, "image", test.existing)
			}

			for _, image := range test.images {
				dockerHas(runner, "image", image)
			}

			if err := runDockerStep(step, test.command); err != nil {
				t.Fatalf("%v, output %s", err, output)
			}

			directory, _ := os.Getwd()
			want := make([]string, len(test.want))

			for index, line := range test.want {
				want[index] = strings.ReplaceAll(line, "PWD", directory)
			}

			if got := runner.Lines(); !slices.Equal(got, want) {
				t.Fatalf(
					"ran\n%s\nwant\n%s\noutput %s",
					strings.Join(got, "\n"),
					strings.Join(want, "\n"),
					output,
				)
			}
		})
	}
}

// recordSleeps replaces the sleeps of the steps with a record of them.
func recordSleeps(t *testing.T) *[]time.Duration {
	t.Helper()

	var slept []time.Duration

	sleepFor = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}

	t.Cleanup(func() { sleepFor = sleepContext })

	return &slept
}

func TestDockerPullRetriesUntilTheImageExists(t *testing.T) {
	slept := recordSleeps(t)
	step, output, runner := dockerProject(
		t,
		map[string]string{"ci_exec_build": "false"},
		"abc123",
		"",
		"false",
	)
	runner.Responses = slices.Insert(runner.Responses, 0, (&processtest.Response{
		Prefix: []string{"docker", "pull", dockerRegistry + "/server:abc123"}, ExitCode: 1, Stderr: "manifest unknown: manifest unknown",
	}).Once())

	if err := runDockerStep(step, "artifact-prepare"); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(*slept, []time.Duration{30 * time.Second}) ||
		strings.Count(output.String(), "- Pulling the existing image abc123.") != 2 ||
		!strings.Contains(
			output.String(),
			"- WARNING: Image abc123 not found from registry. Not building a new image because ci_exec_build is set to 'false' for 'dev' environment. Retry in 30 secs.",
		) {
		t.Fatalf("slept %v, output %s", *slept, output)
	}

	// The images existed, so nothing is pushed.
	if lines := runner.Lines(); slices.ContainsFunc(
		lines,
		func(line string) bool { return strings.HasPrefix(line, "docker push") },
	) ||
		!slices.Contains(
			lines,
			"docker image tag "+dockerRegistry+"/server-builder:latest acme-chat-server-tester:latest",
		) {
		t.Fatalf("ran %q", lines)
	}
}

func TestDockerPullFailsAtOnceWhenARetryCannotHelp(t *testing.T) {
	builder := dockerRegistry + "/server-builder:latest"

	for _, failing := range [][]string{
		{"docker", "pull", dockerRegistry + "/server:abc123"},
		{"docker", "pull", builder},
		{"docker", "image", "tag", builder, "acme-chat-server-builder:abc123"},
	} {
		slept := recordSleeps(t)
		step, _, runner := dockerProject(
			t,
			map[string]string{"ci_exec_build": "false"},
			"abc123",
			"",
			"false",
		)
		runner.Responses = slices.Insert(
			runner.Responses,
			0,
			&processtest.Response{
				Prefix:   failing,
				ExitCode: 5,
				Stderr:   "unauthorized: authentication required",
			},
		)

		if err := runDockerStep(
			step,
			"artifact-prepare",
		); !errors.Is(err, ExitStatus(5)) ||
			len(*slept) != 0 {
			t.Fatalf("%q: %v, slept %v, ran %q", failing, err, *slept, runner.Lines())
		}
	}
}

func TestDockerPullGivesUpAfterTheRetries(t *testing.T) {
	slept := recordSleeps(t)
	step, output, runner := dockerProject(
		t,
		map[string]string{"ci_exec_build": "false"},
		"abc123",
		"",
		"false",
	)
	errorOutput := &bytes.Buffer{}
	step.streams.Stderr = errorOutput
	runner.Responses = slices.Insert(
		runner.Responses,
		0,
		&processtest.Response{Prefix: []string{"docker", "pull"}, ExitCode: 1, Stderr: "not found"},
	)

	if err := runDockerStep(
		step,
		"artifact-prepare",
	); !errors.Is(err, ExitStatus(1)) ||
		len(*slept) != pullRetries ||
		!strings.Contains(
			errorOutput.String(),
			"- ERROR: Image abc123 not found from registry even after multiple retries.",
		) ||
		strings.Contains(output.String(), "ERROR") {
		t.Fatalf("%v, slept %d times, output %s, errors %s", err, len(*slept), output, errorOutput)
	}

	if pulls := runner.Lines(); len(pulls) != 1+pullRetries+1 {
		t.Fatalf("ran %d commands", len(pulls))
	}
}

func TestDockerLocalRegistryShipsImagesOverSSH(t *testing.T) {
	local := map[string]string{
		"taito_container_registry_provider": "local",
		"LINUX_SUDO":                        "sudo",
		"taito_setv":                        "set -x",
	}
	step, output, runner := dockerProject(t, local, "abc123", "", "false")

	if err := runDockerStep(step, "artifact-prepare"); err != nil {
		t.Fatal(err)
	}

	untested := dockerRegistry + "/server:abc123-untested"
	want := slices.Concat(
		[]string{"docker manifest inspect " + dockerRegistry + "/server:abc123"},
		serverBuilds(true),
	)

	if got := runner.Lines(); !slices.Equal(got[:3], want) || len(runner.Calls) != 4 ||
		!slices.Equal(
			runner.Calls[3].Arguments[3:],
			[]string{"--", untested, "host.example.com"},
		) ||
		!strings.Contains(
			runner.Calls[3].Arguments[2],
			`docker save "$1" | ssh "${@:3}" -C "$2" ${LINUX_SUDO:-} docker load`,
		) {
		t.Fatalf("ran %q", got)
	}

	if strings.Contains(output.String(), "1 "+untested) {
		t.Fatalf("output %s", output)
	}

	// Release and the version tag tag the shipped images on the host.
	image := dockerRegistry + "/server:abc123"
	tagOnHost := func(source, destination string) []string {
		return []string{
			"ssh",
			"host.example.com",
			"sudo bash -c 'set -e\nset -x\ndocker tag " + source + " " + destination + "'",
		}
	}

	for _, test := range []struct {
		command string
		files   []string
		want    [][]string
	}{
		{"artifact-release", nil, [][]string{tagOnHost(untested, image)}},
		{"artifact-push", []string{"taitoflag_images_exist", "taitoflag_version"}, [][]string{tagOnHost(image, dockerRegistry+"/server:1.2.3")}},
	} {
		step, output, runner = dockerProject(t, local, "abc123")

		for _, file := range test.files {
			writeFile(t, file, "1.2.3\n", 0o644)
		}

		if err := runDockerStep(step, test.command); err != nil {
			t.Fatal(err)
		}

		var got [][]string

		for _, call := range runner.Calls {
			got = append(got, call.Arguments)
		}

		if !slices.EqualFunc(got, test.want, slices.Equal) ||
			strings.Contains(output.String(), "2 "+image) {
			t.Fatalf("%s ran %q, output %s", test.command, got, output)
		}
	}
}

func TestDockerLocalRegistryNeitherPullsNorTagsTheExistingImages(t *testing.T) {
	step, output, runner := dockerProject(
		t,
		map[string]string{"taito_container_registry_provider": "local", "ci_exec_build": "false"},
		"abc123",
		"",
		"false",
	)

	if err := runDockerStep(step, "artifact-prepare"); err != nil {
		t.Fatal(err)
	}

	if got := runner.Lines(); !slices.Equal(
		got,
		[]string{"docker manifest inspect " + dockerRegistry + "/server:abc123"},
	) ||
		!strings.Contains(output.String(), "- Using the local images.") {
		t.Fatalf("ran %q, output %s", got, output)
	}
}

func TestDockerPushOfALatestTagOnlyWarns(t *testing.T) {
	step, output, runner := dockerProject(t, nil, "abc123")
	runner.Responses = slices.Insert(
		runner.Responses,
		0,
		&processtest.Response{
			Prefix:   []string{"docker", "push", dockerRegistry + "/server:latest"},
			ExitCode: 1,
		},
	)

	if err := runDockerStep(step, "artifact-push"); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(
		output.String(),
		"WARNING: Pushing latest tag failed. Tag immutability enabled on image repository?",
	) {
		t.Fatalf("output %s", output)
	}

	runner.Responses = slices.Insert(
		runner.Responses,
		0,
		&processtest.Response{Prefix: []string{"docker", "push"}, ExitCode: 3},
	)

	if err := runDockerStep(step, "artifact-push"); !errors.Is(err, ExitStatus(3)) {
		t.Fatalf("a failed push of the untested image: %v", err)
	}
}

func TestDockerStepsRejectTargetsOutsideTaitoTargets(t *testing.T) {
	// The server-v2 target does not include server.
	for _, command := range []string{"artifact-build", "artifact-push", "artifact-release"} {
		step, output, runner := dockerProject(
			t,
			map[string]string{
				"taito_targets":              "server-v2 client",
				"taito_ci_pull_docker_cache": "false",
			},
			"abc123",
		)
		errorOutput := &bytes.Buffer{}
		step.streams.Stderr = errorOutput

		if err := runDockerStep(
			step,
			command,
		); !errors.Is(err, ExitStatus(1)) ||
			!strings.Contains(errorOutput.String(), "not included in taito_targets") ||
			strings.Contains(output.String(), "ERROR") {
			t.Fatalf(
				"%s: %v, output %s, errors %s, ran %q",
				command,
				err,
				output,
				errorOutput,
				runner.Lines(),
			)
		}
	}
}

func TestDockerStepsRequireAnImageTag(t *testing.T) {
	for _, command := range []string{"artifact-build", "artifact-prepare", "artifact-push", "artifact-release"} {
		step, output, runner := dockerProject(t, nil)

		if err := runDockerStep(
			step,
			command,
		); !errors.Is(err, ExitStatus(1)) ||
			!strings.Contains(output.String(), "ERROR: Image tag not given") ||
			len(runner.Calls) != 0 {
			t.Fatalf("%s: %v, output %s, ran %q", command, err, output, runner.Lines())
		}
	}
}

func TestDockerBuildNamesTheSavedArchives(t *testing.T) {
	step, output, _ := dockerProject(
		t,
		map[string]string{"taito_docker_new_params": "true", "taito_ci_pull_docker_cache": "false"},
		"abc123",
		"",
		"true",
	)

	if err := runDockerStep(step, "artifact-build"); err != nil {
		t.Fatal(err)
	}

	if !strings.HasSuffix(
		output.String(),
		"\nSaved the images to server-tester.docker and server.docker\n",
	) {
		t.Fatalf("output %s", output)
	}
}

func TestDockerSkipsThePushAndPackagingOfSkippedBuilds(t *testing.T) {
	step, output, _ := dockerProject(
		t,
		map[string]string{
			"taito_target":                           "client",
			"taito_ci_cache_all_targets_with_docker": "true",
		},
		"abc123",
		"",
		"false",
	)

	if err := runDockerStep(step, "artifact-prepare"); err != nil {
		t.Fatal(err)
	}

	if want := "Skipping build. Target is not a container and its Dockerfile does not exist.\nSkipping push and packaging, since the build was skipped.\n"; output.String() != want {
		t.Fatalf("output %q", output)
	}
}

// bakeManifests records the Bake manifests of the step.
func bakeManifests(t *testing.T, runner *processtest.Runner) *[]bakeFile {
	t.Helper()

	var manifests []bakeFile

	runner.On("docker", "buildx", "bake").Respond = func(command process.Command) string {
		file := command.Arguments[slices.Index(command.Arguments, "-f")+1]
		data, err := os.ReadFile(file)

		if err != nil {
			t.Error(err)
		}

		var manifest bakeFile

		if err := json.Unmarshal(data, &manifest); err != nil {
			t.Error(err)
		}

		manifests = append(manifests, manifest)

		return ""
	}

	return &manifests
}

type bakeFile struct {
	Target map[string]struct {
		Tags      []string          `json:"tags"`
		Contexts  map[string]string `json:"contexts"`
		CacheFrom []string          `json:"cache-from"`
		CacheTo   []string          `json:"cache-to"`
		Output    []string          `json:"output"`
		Stage     string            `json:"target"`
	} `json:"target"`
}

func TestDockerBakeUsesAReadOnlyRegistryCacheAndPushesOnlyTheUntestedTag(t *testing.T) {
	step, output, runner := dockerProject(t, map[string]string{
		"taito_docker_build_mode":            "bake",
		"taito_docker_cache_branch":          "feature/cache",
		"taito_docker_cache_fallback_branch": "dev",
		"taito_docker_cache_write":           "false",
		"ci_exec_test":                       "false",
	}, "abc123", "", "false")
	manifests := bakeManifests(t, runner)

	if err := runDockerStep(step, "artifact-prepare"); err != nil {
		t.Fatal(err)
	}

	R := dockerRegistry
	runtime, builder := (*manifests)[0].Target["runtime"], (*manifests)[0].Target["builder"]

	cacheFrom := []string{
		"type=registry,ref=" + R + "/server-cache:feature-cache",
		"type=registry,ref=" + R + "/server-cache:dev",
	}

	if !slices.Equal(runtime.CacheFrom, cacheFrom) ||
		len(runtime.CacheTo) != 0 ||
		len(builder.CacheTo) != 0 ||
		!slices.Equal(runtime.Tags, []string{R + "/server:abc123-untested"}) ||
		!slices.Equal(runtime.Output, []string{"type=registry"}) ||
		!slices.Equal(builder.Output, []string{"type=cacheonly"}) {
		t.Fatalf("manifest %+v", *manifests)
	}

	if pushed, _ := os.ReadFile(imagesPushedFlag); string(pushed) != R+"/server:abc123-untested\n" {
		t.Fatalf("pushed %q", pushed)
	}

	for _, line := range runner.Lines() {
		if strings.HasPrefix(line, "docker pull") || strings.HasPrefix(line, "docker push") ||
			strings.HasPrefix(line, "docker buildx build") {
			t.Fatalf("ran %q", runner.Lines())
		}
	}

	if !strings.Contains(
		output.String(),
		"Docker build mode: bake, builder: default, cache: registry, output: push, builder output: none",
	) {
		t.Fatalf("output %s", output)
	}
}

func TestDockerBakeKeepsALocalBuilderForTests(t *testing.T) {
	step, _, runner := dockerProject(
		t,
		map[string]string{"taito_docker_build_mode": "bake", "taito_docker_cache": "builder"},
		"abc123",
		"",
		"false",
	)
	manifests := bakeManifests(t, runner)

	if err := runDockerStep(step, "artifact-prepare"); err != nil {
		t.Fatal(err)
	}

	runtime, builder := (*manifests)[0].Target["runtime"], (*manifests)[0].Target["builder"]

	if !slices.Equal(builder.Output, []string{"type=docker"}) ||
		!slices.Contains(builder.Tags, "acme-chat-server-tester:latest") ||
		!slices.Equal(runtime.Output, []string{"type=registry"}) ||
		runtime.Contexts["acme-chat-server-builder:abc123"] != "target:builder" {
		t.Fatalf("manifest %+v", *manifests)
	}

	if !slices.ContainsFunc(runner.Lines(), func(line string) bool {
		return strings.HasPrefix(line, "docker buildx bake -f ") &&
			strings.HasSuffix(line, " runtime builder")
	}) {
		t.Fatalf("ran %q", runner.Lines())
	}
}

func TestDockerBakeRejectsInvalidSettings(t *testing.T) {
	for _, test := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"taito_docker_cache": "gha"}, "needs ACTIONS_RUNTIME_TOKEN"},
		{map[string]string{"taito_docker_cache": "s3"}, "Unknown taito_docker_cache 's3'"},
		{map[string]string{"taito_docker_output": "tar"}, "Unknown taito_docker_output 'tar'"},
		{map[string]string{"taito_docker_push_builder": "true", "taito_container_registry_provider": "local"}, "not supported with the local container registry"},
		{map[string]string{"taito_docker_builder": "remote-builder", "taito_docker_builder_driver": "remote"}, "needs taito_docker_builder_endpoint"},
		{map[string]string{"taito_docker_build_mode": "fast"}, "Unknown taito_docker_build_mode 'fast'"},
	} {
		env := map[string]string{"taito_docker_build_mode": "bake"}
		maps.Copy(env, test.env)
		step, output, runner := dockerProject(t, env, "abc123", "", "false")
		runner.On("docker", "buildx", "inspect", "remote-builder").Fails(1, "no builder")

		if err := runDockerStep(
			step,
			"artifact-prepare",
		); !errors.Is(err, ExitStatus(1)) ||
			!strings.Contains(output.String(), test.want) ||
			slices.ContainsFunc(
				runner.Lines(),
				func(line string) bool { return strings.HasPrefix(line, "docker buildx bake") },
			) {
			t.Fatalf("%v: %v, output %s", test.env, err, output)
		}
	}
}

func TestDockerBakeCreatesTheConfiguredBuilder(t *testing.T) {
	step, output, runner := dockerProject(t, map[string]string{
		"taito_docker_build_mode":     "bake",
		"taito_docker_cache":          "builder",
		"taito_docker_builder":        "ci",
		"taito_docker_builder_driver": "docker-container",
	}, "abc123", "", "false")
	runner.On("docker", "buildx", "inspect", "ci").Fails(1, "no builder").Once()
	runner.On("docker", "buildx", "inspect", "ci").
		Returns("Name: ci\nNodes:\nDriver: docker-container\nBuildKit version: v0.20\n")

	if err := runDockerStep(step, "artifact-prepare"); err != nil {
		t.Fatal(err)
	}

	if lines := runner.Lines(); !slices.Contains(
		lines,
		"docker buildx create --name ci --driver docker-container",
	) ||
		!slices.ContainsFunc(
			lines,
			func(line string) bool { return strings.HasPrefix(line, "docker buildx bake --builder ci -f ") },
		) {
		t.Fatalf("ran %q", lines)
	}

	if !strings.Contains(output.String(), "NOTE: Builder 'ci' was just created") ||
		!strings.Contains(
			output.String(),
			"Name: ci\nDriver: docker-container\nBuildKit version: v0.20\n",
		) {
		t.Fatalf("output %s", output)
	}
}

func TestDockerBakeFailureKeepsNoPushesOrManifest(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())

	step, _, runner := dockerProject(
		t,
		map[string]string{"taito_docker_build_mode": "bake", "ci_exec_test": "false"},
		"abc123",
		"",
		"false",
	)
	runner.On("docker", "buildx", "bake").Fails(42, "failed")
	writeFile(
		t,
		imagesPushedFlag,
		"unrelated-image\n"+dockerRegistry+"/server:abc123-untested\n",
		0o644,
	)

	if err := runDockerStep(step, "artifact-prepare"); !errors.Is(err, ExitStatus(42)) {
		t.Fatalf("error %v", err)
	}

	if pushed, _ := os.ReadFile(imagesPushedFlag); string(pushed) != "unrelated-image\n" {
		t.Fatalf("pushed %q", pushed)
	}

	tempDirIsEmpty(t)

	if slices.ContainsFunc(
		runner.Lines(),
		func(line string) bool { return strings.HasPrefix(line, "docker push") },
	) {
		t.Fatalf("ran %q", runner.Lines())
	}
}

func TestDockerBakePromotionKeepsTheRegistryError(t *testing.T) {
	step, _, runner := dockerProject(
		t,
		map[string]string{"taito_docker_build_mode": "bake"},
		"abc123",
	)
	runner.On("docker", "buildx", "imagetools", "create").Fails(43, "denied")

	if err := runDockerStep(step, "artifact-release"); !errors.Is(err, ExitStatus(43)) {
		t.Fatalf("error %v", err)
	}
}

func TestDockerBakeVersionTagsThePushedUntestedImage(t *testing.T) {
	step, _, runner := dockerProject(
		t,
		map[string]string{"taito_docker_build_mode": "bake"},
		"abc123",
	)
	writeFile(t, "taitoflag_version", "2.0.0\n", 0o644)
	writeFile(t, imagesPushedFlag, dockerRegistry+"/server:abc123-untested\n", 0o644)

	if err := runDockerStep(step, "artifact-push"); err != nil {
		t.Fatal(err)
	}

	server := dockerRegistry + "/server"

	if got := runner.Lines(); !slices.Equal(
		got,
		[]string{
			"docker buildx imagetools create --tag " + server + ":2.0.0 " + server + ":abc123-untested",
		},
	) {
		t.Fatalf("ran %q", got)
	}
}

func TestDockerPackageFillsTheAssetPathsAndZips(t *testing.T) {
	step, _, runner := dockerProject(t, map[string]string{
		"taito_target": "admin", "taito_targets": "admin", "taito_static_contents": "admin",
		"taito_cdn_project_path": "cdn/acme", "taito_cdn_domain": "https://cdn.example.com",
	}, "abc123")
	service := "tmp/admin/service/"
	writeFile(
		t,
		service+"index.html",
		`<base href="BASE_PATH/"><script src="ASSETS_DOMAIN/ASSETS_PATH/main.js"></script><a href="x//assets">`+"\n",
		0o644,
	)
	writeFile(t, service+"js/runtime.1a2b.js", "p=\"ASSETS_PATH/\"\n", 0o644)
	writeFile(
		t,
		service+"manifest.json",
		"{\n  \"start_url\": \"/\",\n  \"icon\": \"ASSETS_PATH/icon.png\"\n}\n",
		0o644,
	)
	writeFile(t, service+"other.js", "ASSETS_PATH\n", 0o644)
	// zip would add to the archive of the previous build.
	writeFile(t, "tmp/admin.zip", "old", 0o644)

	if err := step.dockerPackage(step.dockerArgs(false, true)); err != nil {
		t.Fatal(err)
	}

	if fileExists("tmp/admin.zip") {
		t.Error("kept the previous archive")
	}

	for file, want := range map[string]string{
		"index.html":         `<base href="/admin/"><script src="https://cdn.example.com/cdn/acme/abc123/admin/main.js"></script><a href="x/assets">` + "\n",
		"js/runtime.1a2b.js": "p=\"cdn/acme/abc123/admin/\"\n",
		"manifest.json":      "{\n  \"icon\": \"cdn/acme/abc123/admin/icon.png\"\n}\n",
		"other.js":           "ASSETS_PATH\n",
	} {
		if data, _ := os.ReadFile(service + file); string(data) != want {
			t.Errorf("%s = %q, want %q", file, data, want)
		}
	}

	if calls := runner.Calls; len(calls) != 3 || calls[2].Directory != "./tmp/admin/service" ||
		process.QuoteArgs(calls[2].Arguments) != "zip -rq ../../admin.zip ." {
		t.Fatalf("ran %q", runner.Lines())
	}
}

func TestDockerPackageServesTheRootPathTargetsAtTheRoot(t *testing.T) {
	for _, test := range []struct {
		roots, target, want string
	}{
		{"", "client", `<base href="/">`},
		{"", "admin", `<base href="/admin/">`},
		{"web admin", "admin", `<base href="/">`},
		{"web", "client", `<base href="/client/">`},
	} {
		step, _, _ := dockerProject(t, map[string]string{
			"taito_target":            test.target,
			"taito_targets":           test.target,
			"taito_static_contents":   test.target,
			"taito_root_path_targets": test.roots,
		}, "abc123")
		index := "tmp/" + test.target + "/service/index.html"
		writeFile(t, index, `<base href="BASE_PATH/">`, 0o644)

		if err := step.dockerPackage(step.dockerArgs(false, true)); err != nil {
			t.Fatal(err)
		}

		if data, _ := os.ReadFile(index); string(data) != test.want {
			t.Errorf("%+v: %s", test, data)
		}
	}
}

func TestDockerLoadSelectsTheSavedArchives(t *testing.T) {
	step, _, runner := dockerProject(t, nil)

	for _, file := range []string{"web tester-tester.docker", "web.docker", ".hidden.docker", "notes.txt"} {
		writeFile(t, file, "", 0o644)
	}

	if err := os.Mkdir("ignored.docker", 0o755); err != nil {
		t.Fatal(err)
	}

	if err := runDockerStep(step, "artifact-load"); err != nil {
		t.Fatal(err)
	}

	step.args = []string{"tester"}

	if err := runDockerStep(step, "artifact-load"); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"docker load --input 'web tester-tester.docker'",
		"docker load --input web.docker",
		"docker load --input 'web tester-tester.docker'",
	}

	if got := runner.Lines(); !slices.Equal(got, want) {
		t.Fatalf("ran %q", got)
	}
}

func TestDockerRegistryLoginResetsCredentialsInLocalCI(t *testing.T) {
	for _, test := range []struct {
		env  map[string]string
		want []string
	}{
		{map[string]string{"taito_command_root_context": "ci-run"}, []string{"docker logout registry.example.com", "docker login registry.example.com"}},
		{map[string]string{"taito_command_root_context": "build-prepare"}, nil},
		{map[string]string{"taito_command_root_context": "ci-run", "taito_container_registry": "local/acme"}, nil},
		{map[string]string{"taito_command_root_context": "ci-run", "taito_container_registry": ""}, nil},
		{map[string]string{"taito_command_root_context": "build-prepare", "taito_container_registry": ""}, nil},
	} {
		step, _, runner := dockerProject(t, test.env)
		runner.On("docker", "logout").Fails(1, "not logged in")

		if err := runDockerStep(step, "build-prepare"); err != nil {
			t.Fatalf("%v: %v", test.env, err)
		}

		if got := helmLines(runner); !slices.Equal(got, test.want) {
			t.Fatalf("%v: ran %q", test.env, got)
		}
	}
}

func TestDockerStepsApplyToBuiltTargets(t *testing.T) {
	step, _, _ := dockerProject(
		t,
		map[string]string{"taito_target": "database", "taito_functions": "worker"},
	)

	for _, added := range dockerSteps() {
		if added.step.When != nil && added.step.When(step) {
			t.Errorf("%s applies to a database", added.command)
		}
	}

	step.getenv = func(name string) string {
		return map[string]string{"taito_target": "worker", "taito_functions": "worker"}[name]
	}

	for _, added := range dockerSteps() {
		if added.step.When != nil && !added.step.When(step) {
			t.Errorf("%s does not apply to a function", added.command)
		}
	}
}

// testProject is the server target with a test executable and two test
// suites.
func testProject(
	t *testing.T,
	env map[string]string,
	args ...string,
) (nativeStep, *bytes.Buffer, *processtest.Runner) {
	t.Helper()

	step, output, runner := dockerProject(t, env, args...)
	step.environment = []string{
		"test_all_API_URL=http://server:8080",
		"test_server_TOKEN=a b",
		"other_test_all_X=1",
		"test_client_Y=2",
	}

	writeFile(t, "server/test.sh", "", 0o755)
	writeFile(t, "server/test-suites", "api\ne2e smoke\n", 0o644)

	return step, output, runner
}

const testOptions = "-e taito_running_tests=true -e taito_target_env=dev -e taito_env=dev -e taito_mode=MODE --env-file " + testFile

// testFile is the file of the test variables, as testScripts names it.
const testFile = "./.taito-test-N.env"

// testTrap removes the file of the test variables at the end of a script.
const testTrap = "trap 'rm -f " + testFile + "' EXIT && "

// testScripts are the host scripts that the runner ran, with the random
// part of the names of the files of test variables replaced by N.
func testScripts(runner *processtest.Runner) []string {
	scripts := composeScripts(runner)

	for index, script := range scripts {
		scripts[index] = testFileName.ReplaceAllString(script, "./.taito-test-N.env")
	}

	return scripts
}

var testFileName = regexp.MustCompile(`\./\.taito-test-[0-9]+\.env`)

func TestDockerTestRunsTheSuitesInTheLocalContainer(t *testing.T) {
	step, output, runner := testProject(
		t,
		map[string]string{"taito_env": "local", "taito_target_env": "local", "taito_mode": ""},
		"",
		"only",
	)

	if err := runDockerStep(step, "util-test"); err != nil {
		t.Fatal(err)
	}

	options := strings.NewReplacer("=dev", "=local", "MODE", "").Replace(testOptions)
	suite := func(name string) string {
		return "(echo && echo 'TEST server:local suite=" + name + "' && echo 'Not running init (ci_exec_test_init=false)' && export " +
			podLine(
				"acme-chat-server",
				"",
			) + " && docker exec " + options + " -it \"${pod:?container of the target is not running}\" ./test.sh " + name + " only)"
	}

	want := testTrap + ":  && " + suite("api") + " && " + suite("e2e") + " && " + suite("smoke") +
		" && :"

	if scripts := testScripts(runner); !slices.Equal(scripts, []string{want}) {
		t.Fatalf("ran %q", scripts)
	}

	if !strings.HasPrefix(output.String(), "Running tests for server in local environment\n\n") {
		t.Fatalf("output %s", output)
	}
}

func TestDockerTestRunsTheTesterImageWithACopyOfTheComposeFile(t *testing.T) {
	step, _, runner := testProject(t, map[string]string{
		"ci_exec_test_init":    "true",
		"taito_options":        "-v",
		"COMPOSE_PROJECT_NAME": "acme",
		"taito_env":            "prod",
		"taito_target_env":     "canary",
	}, "api")
	runner.On("whoami").Returns("root\n")

	const project = "services:\n  acme-chat-server-cicd:\n    user: taito\n"

	writeFile(t, "docker-compose-cicd.yaml", project, 0o644)

	var copied string

	runner.On("/bin/bash", "-c", `taito::execute_on_host_fg "$1"`).Respond = func(process.Command) string {
		data, _ := os.ReadFile(".taito-ci-docker-compose-cicd.yaml")
		copied = string(data)

		return ""
	}

	if err := runDockerStep(step, "util-test"); err != nil {
		t.Fatal(err)
	}

	options := strings.NewReplacer("target_env=dev", "target_env=canary", "taito_env=dev", "taito_env=prod", "MODE", "ci", "--env-file", "--env-from-file").
		Replace(testOptions)
	file := "./.taito-ci-docker-compose-cicd.yaml"
	want := []string{
		testTrap + "(docker image tag acme-chat-server-tester:latest acme-chat-server-cicd:latest || (echo 'ERROR: Container acme-chat-server-tester:latest must be built " +
			"before tests can be run. HINT: taito-go start' >&2 && (exit 1))) && :  && (echo && echo 'TEST server:prod suite=api' && " +
			"taito_skip_override=false taito-go -v init:prod --clean && DOCKER_HOST_PATH=. COMPOSE_PROJECT_NAME=acme " +
			"docker compose -f " + file + " run --rm " + options + " acme-chat-server-cicd sh -c 'sleep 5 && ./test.sh api') && :",
		"DOCKER_HOST_PATH=. docker compose -f " + file + " down || echo OK",
	}

	if scripts := testScripts(runner); !slices.Equal(scripts, want) {
		t.Fatalf("ran\n%s\nwant\n%s", strings.Join(scripts, "\n"), strings.Join(want, "\n"))
	}

	if !strings.Contains(copied, "\n    user: root\n") || fileExists(file) {
		t.Fatalf("copy %q, left behind %v", copied, fileExists(file))
	}

	if data, _ := os.ReadFile("docker-compose-cicd.yaml"); string(data) != project {
		t.Fatalf("compose file %s", data)
	}
}

func TestDockerTestStopsTheComposeContainersAfterAFailureAndMasksSecrets(t *testing.T) {
	step, output, runner := testProject(
		t,
		map[string]string{"taito_env": "prod", "taito_target_env": "prod", "taito_verbose": "true"},
		"api",
	)
	writeFile(t, "docker-compose-cicd.yaml", "services:\n  acme-chat-server-cicd:\n", 0o644)
	runner.On("/bin/bash", "-c", `taito::execute_on_host_fg "$1"`).Once().Fails(1, "")

	if err := runDockerStep(step, "util-test"); exitCode(err) != 1 {
		t.Fatalf("failed suite: %v", err)
	}

	if scripts := composeScripts(
		runner,
	); len(scripts) == 0 ||
		!strings.HasSuffix(scripts[len(scripts)-1], " down || echo OK") {
		t.Fatalf("left the containers running: %q", scripts)
	}

	if strings.Contains(output.String(), "a b") ||
		!strings.Contains(output.String(), "--env-from-file ./.taito-test-") {
		t.Fatalf("printed the test secret: %s", output)
	}

	// taito::execute_on_host_fg would echo the unmasked script to taito_vout.
	tests := slices.IndexFunc(runner.Calls, func(call process.Command) bool {
		return len(call.Arguments) == 5 && strings.Contains(call.Arguments[4], "TEST server:prod")
	})

	if tests < 0 || !slices.Contains(runner.Calls[tests].Environment, "taito_vout=/dev/null") {
		t.Fatalf("the helper echoes the script: %q", runner.Lines())
	}
}

func TestDockerTestRunsTheDevelopmentImageAndWarnsAboutTheFilter(t *testing.T) {
	step, output, runner := testProject(t, map[string]string{"taito_mode": ""}, "missing")

	if err := runDockerStep(step, "util-test"); err != nil {
		t.Fatal(err)
	}

	if scripts := testScripts(runner); len(scripts) != 1 ||
		!strings.HasPrefix(
			scripts[0],
			testTrap+"(docker image tag chat_acme-chat-server acme-chat-server:latest || ",
		) ||
		!strings.HasSuffix(
			scripts[0],
			` --network=host -v "$(pwd)"/server:/server --entrypoint sh acme-chat-server:latest ./test.sh api) && :`,
		) {
		t.Fatalf("ran %q", scripts)
	}

	if !strings.Contains(
		output.String(),
		"WARNING: No suite found with filter: missing\nRunning the default test suite: api\n",
	) {
		t.Fatalf("output %s", output)
	}
}

// TestDockerTestQuotesTheValuesForTheNestedShells runs the generated host
// script with stub docker, sleep and taito commands. The docker stub runs
// the sh -c script of the test container, where ./test.sh records its
// arguments.
func TestDockerTestQuotesTheValuesForTheNestedShells(t *testing.T) {
	step, _, runner := testProject(
		t,
		map[string]string{"ci_exec_test_init": "true", "COMPOSE_PROJECT_NAME": "acme's x"},
		"SUITE",
		`it's "SUITE" x`,
	)
	writeFile(t, "server/test-suites", "a SUITE\n", 0o644)
	writeFile(t, "docker-compose-test.yaml", "services:\n  acme-chat-server-test:\n", 0o644)

	stubs := t.TempDir()
	writeFile(
		t,
		stubs+"/docker",
		"#!/bin/sh\nwhile [ $# -gt 0 ]; do if [ \"$1\" = -c ]; then exec sh -c \"$2\"; fi; shift; done\n",
		0o755,
	)
	writeFile(t, stubs+"/sleep", "#!/bin/sh\n", 0o755)
	writeFile(t, stubs+"/taito-go", "#!/bin/sh\necho \"$@\" >> taito.log\n", 0o755)
	writeFile(
		t,
		"test.sh",
		"#!/bin/sh\nprintf '[%s]' \"$@\" >> tests.log\necho >> tests.log\n",
		0o755,
	)
	t.Setenv("PATH", stubs+":"+os.Getenv("PATH"))

	if err := runDockerStep(step, "util-test"); err != nil {
		t.Fatal(err)
	}

	scripts := composeScripts(runner)

	if len(scripts) != 2 {
		t.Fatalf("ran %q", scripts)
	}

	var output bytes.Buffer

	if err := (process.Exec{}).Run(
		t.Context(),
		process.New("", "/bin/sh", "-c", scripts[0]),
		process.IO{Stdout: &output, Stderr: &output},
	); err != nil {
		t.Fatalf("%v: %s\n%s", err, output.String(), scripts[0])
	}

	tests, _ := os.ReadFile("tests.log")
	inits, _ := os.ReadFile("taito.log")

	// The script removes the file of the test variables when it ends.
	if files, _ := os.ReadDir(
		".",
	); slices.ContainsFunc(
		files,
		func(file os.DirEntry) bool { return strings.HasPrefix(file.Name(), ".taito-test-") },
	) {
		t.Error("the script left the file of the test variables")
	}

	// Every word of the matching line is a suite.
	if string(tests) != `[a][it's "SUITE" x]`+"\n"+`[SUITE][it's "SUITE" x]`+"\n" ||
		string(inits) != "init:dev --clean\ninit:dev --clean\n" ||
		!strings.Contains(
			output.String(),
			"TEST server:dev suite=a\n\nTEST server:dev suite=SUITE\n",
		) {
		t.Fatalf("tests %q, init %q, output %s", tests, inits, output.String())
	}
}

func TestDockerTestPrintsTheComposeLogsOfAFailure(t *testing.T) {
	for _, composeFile := range []string{"", "docker-compose-test.yaml"} {
		step, _, runner := testProject(t, map[string]string{"taito_verbose": "true"}, "api")
		runner.On("/bin/bash", "-c", `taito::execute_on_host_fg "$1"`).Fails(2, "").Once()

		want := 1

		if composeFile != "" {
			writeFile(t, composeFile, "services: {}\n", 0o644)

			want = 2
		}

		if err := runDockerStep(step, "util-test"); !errors.Is(err, ExitStatus(1)) {
			t.Fatalf("error %v", err)
		}

		if scripts := composeScripts(runner); len(scripts) != want ||
			want == 2 &&
				scripts[1] != "echo --- ALL CONTAINER LOGS ---; docker compose -f ./docker-compose-test.yaml logs" {
			t.Fatalf("ran %q", scripts)
		}
	}
}

func TestDockerTestSkipsWithoutTestsOrInCIWithoutTesting(t *testing.T) {
	step, _, runner := testProject(t, map[string]string{"ci_exec_test": "false"})

	if err := runDockerStep(step, "util-test"); err != nil || len(runner.Calls) != 0 {
		t.Fatalf("%v, ran %q", err, runner.Lines())
	}

	step, _, runner = dockerProject(t, nil)

	if err := runDockerStep(step, "util-test"); err != nil || len(runner.Calls) != 0 {
		t.Fatalf("%v, ran %q", err, runner.Lines())
	}
}

func TestMapSharedDirRestoresTheSymlinkAfterTheBuild(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "shared/a.txt", "a", 0o644)

	if err := os.MkdirAll("server", 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink("../shared", "server/shared"); err != nil {
		t.Fatal(err)
	}

	step, _, runner := testStep(t, nil)
	job := dockerJob{nativeStep: step}
	job.serviceDir = "./server"

	restore, err := job.mapSharedDir()

	if err != nil || symlink("server/shared") || runner.Text() != "cp -r ./shared ./server/shared" {
		t.Fatalf("mapped: %v, ran %q", err, runner.Lines())
	}

	// The fake cp copies nothing; the copy of a real one is removed too.
	writeFile(t, "server/shared/a.txt", "stale", 0o644)
	restore()

	if link, err := os.Readlink("server/shared"); err != nil || link != "../shared" {
		t.Fatalf("restored %q, %v", link, err)
	}
}
