package bridge

import (
	"cmp"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// dockerRun is a docker run of the tools container.
type dockerRun struct {
	interactive bool
	// root runs the container as root, with the Docker socket.
	root            bool
	containerHome   string
	admin           bool
	user            string
	home            string
	project         string
	image           string
	entrypoint      string
	platform        string
	privileged      bool
	networks        []string
	links           []string
	settings        []string
	userMounts      []string
	projectMounts   []string
	publish         string
	extensionMounts []string
}

func (run dockerRun) arguments(command []string) []string {
	args := []string{"docker", "run"}

	if run.interactive {
		args = append(args, "-it")
	}

	containerHome := cmp.Or(run.containerHome, containerHomeOf(run.root))

	if run.root {
		args = append(args, "--user", "0:0", "-v", "/var/run/docker.sock:/var/run/docker.sock")
	} else {
		args = append(args, "--user", run.user)
	}

	if run.publish != "" {
		args = append(args, "-p", run.publish)
	}

	args = append(args, "-w", "/project")

	for _, relative := range []string{".ssh", ".taito", ".terraform.d"} {
		args = append(args, "-v", filepath.Join(run.home, relative)+":"+containerHome+"/"+relative)
	}

	args = append(args, "-v", run.project+":/project")

	if !run.admin {
		for _, relative := range []string{".aws", ".azure", ".config/doctl", ".config/gcloud"} {
			args = append(
				args,
				"-v",
				filepath.Join(run.home, relative)+":"+containerHome+"/"+relative,
			)
		}

		args = append(args,
			"-v", filepath.Join(run.home, ".taito", ".docker")+":"+containerHome+"/.docker",
			"-v", filepath.Join(run.home, ".kube")+":"+containerHome+"/.kube",
		)
	}

	for _, mounts := range [][]string{run.userMounts, run.projectMounts, run.extensionMounts} {
		for _, mount := range mounts {
			args = append(args, "-v", mount)
		}
	}

	for _, network := range run.networks {
		args = append(args, "--network", network)
	}

	for _, link := range run.links {
		args = append(args, "--link", link)
	}

	if run.privileged {
		args = append(args, "--privileged")
	}

	if run.platform != "" {
		args = append(args, "--platform", run.platform)
	}

	for _, setting := range run.settings {
		args = append(args, "-e", setting)
	}

	args = append(args, "--entrypoint", cmp.Or(run.entrypoint, "taito"), "--rm", run.image)

	return append(args, command...)
}

// containerHomeOf is the home directory of the container user.
func containerHomeOf(root bool) string {
	if root {
		return "/root"
	}

	return "/home/taito"
}

// linkDatabases connects a local database command to the project network.
func (launch *host) linkDatabases(params []string) {
	if os.Getenv("taito_target_env") != "local" || strings.HasPrefix(launch.command, "db-add") ||
		!strings.Contains(os.Getenv("taito_plugins"), "-db") ||
		slices.Contains(params, "-h") || slices.Contains(params, "--help") ||
		!strings.HasPrefix(launch.command, "db-") && !strings.HasPrefix(launch.command, "init") {
		return
	}

	cwd, _ := os.Getwd()
	project := strings.ToLower(filepath.Base(cwd))

	if os.Getenv("docker_legacy_networking") == "true" {
		project = strings.NewReplacer("-", "", "_", "").Replace(project)
	}

	for _, network := range strings.Fields(os.Getenv("taito_networks")) {
		launch.networks = append(launch.networks, project+"_"+network)
	}

	if len(launch.networks) > 0 {
		return
	}

	name := os.Getenv("taito_project")

	for _, database := range targetDatabases(os.Getenv) {
		link := name + "-" + database + ":" + name + "-" + database
		launch.printf("# Linking local db:         %s\n", link)
		launch.links = append(launch.links, link)
	}
}

// selectEntrypoint runs the container with the checkout's runtime in
// development mode and from a preview bundle.
func (launch *host) selectEntrypoint(hostOS string, versioned bool) {
	launch.entrypoint = "taito"

	// The binary of a checkout that has its Linux runtime runs that
	// runtime without -d: the image has no runtime of this version.
	if launch.mode == "normal" && !versioned && checkoutRuntime(launch.root) &&
		filepath.Dir(launch.executable) == filepath.Join(launch.root, "bin") {
		launch.mode = "dev"
	}

	switch {
	case launch.mode == "dev":
		launch.containerRoot = "/taito-cli"
		launch.extensionMounts = append(launch.extensionMounts, launch.root+":/taito-cli")
	case launch.mode == "normal" && hostOS != "windows" && versioned &&
		executableFile(filepath.Join(launch.root, "bin", "taito-go-linux-amd64")) &&
		executableFile(filepath.Join(launch.root, "bin", "taito-go-linux-arm64")):
		launch.containerRoot = "/opt/taito-preview"
		launch.extensionMounts = append(
			launch.extensionMounts,
			launch.root+":/opt/taito-preview:ro",
		)
	default:
		return
	}

	launch.entrypoint = launch.containerRoot + "/legacy/src/taito"
}

// checkoutRuntime reports whether the checkout at root has the Linux build
// that legacy/src/taito starts in the container: bin/taito-go-linux, or
// that of one architecture.
func checkoutRuntime(root string) bool {
	for _, name := range []string{"taito-go-linux", "taito-go-linux-arm64", "taito-go-linux-amd64"} {
		if executableFile(filepath.Join(root, "bin", name)) {
			return true
		}
	}

	return false
}

// imageRuntimeOptions are the runtime options that Taito CLI 1.x and early
// preview images do not know: they take them for the command name.
var imageRuntimeOptions = []string{"--plan"}

// checkImageRuntime refuses to pass options to the runtime of the tools
// image that it may not know. The bundled runtime of a checkout or preview
// bundle always knows them; the runtime of the image is asked for its
// contract version first, which starts one more container.
func (launch *host) checkImageRuntime() error {
	option := ""

	for _, name := range launch.options {
		if slices.Contains(imageRuntimeOptions, name) {
			option = name
		}
	}

	if option == "" || launch.entrypoint != "taito" {
		return nil
	}

	image := os.Getenv("taito_image")
	args := []string{"docker", "run", "--rm"}

	if launch.platform != "" {
		args = append(args, "--platform", launch.platform)
	}

	output, _ := launch.runner.Output(
		launch.ctx,
		process.New("", append(args, "--entrypoint", "taito", image, ContractVersionCommand)...),
		io.Discard,
	)
	version := strings.TrimSpace(string(output))

	if got, err := strconv.Atoi(version); err == nil && got >= contractNumber() {
		return nil
	}

	if version == "" || strings.ContainsAny(version, " \n") {
		version = "unknown (Taito CLI 1.x or a failed docker run)"
	}

	return launch.fail(
		"%s: the tools image %s runs Taito CLI contract %s, but %s needs contract %s of this %s.\n"+
			"Update the image with 'docker pull %s', or set taito_image in ~/.taito/taito-config.sh to an image built for this version.",
		commandName(),
		image,
		version,
		option,
		ContractVersion,
		commandName(),
		image,
	)
}

func contractNumber() int {
	number, _ := strconv.Atoi(ContractVersion)
	return number
}

func (launch *host) dockerRun(home string, interactive bool) dockerRun {
	cwd, _ := os.Getwd()

	return dockerRun{
		interactive:   interactive,
		root:          launch.rootUser,
		containerHome: launch.containerHome,
		admin:         launch.admin,
		user:          os.Getenv("taito_host_user"),
		home:          home,
		project:       cwd,
		image:         os.Getenv("taito_image"),
		entrypoint:    launch.entrypoint,
		platform:      launch.platform,
		privileged:    launch.privileged,
		networks:      launch.networks,
		links:         launch.links,
		userMounts:    launch.userMounts,
		projectMounts: strings.Fields(
			os.Getenv("taito_mounts") + " " + os.Getenv("taito_global_mounts"),
		),
		publish:         launch.publish,
		extensionMounts: launch.extensionMounts,
	}
}

// dockerSettings lists the environment of the container runtime in the
// order the Bash launcher used.
func (launch *host) dockerSettings(queues *hostQueues) []string {
	username := ""

	if current, err := user.Current(); err == nil {
		username = current.Username
	}

	setenv("taito_host_username", username)
	settings := []string{
		"taito_enabled_extensions=" + launch.extensionPaths,
		"taito_run=" + queues.containerBackground,
		"taito_run_fg=" + queues.containerForeground,
		"taito_host_username=" + username,
		"taito_host_uname=" + os.Getenv("taito_host_uname"),
		"taito_host_os=" + os.Getenv("taito_host_os"),
		"taito_host_project_path=" + os.Getenv("taito_project_path"),
		"taito_mode=" + launch.mode,
		"taito_docker=true",
		"taito_image_name=" + os.Getenv("taito_image"),
		// Docker reads the key from its client environment.
		"taito_admin_key",
		"taito_organization_param=" + launch.organization,
		"taito_command_context=" + strings.ReplaceAll(os.Getenv("taito_command_context"), " ", "-"),
		"taito_command_root_context=" + strings.ReplaceAll(
			os.Getenv("taito_command_root_context"),
			" ",
			"-",
		),
		"DOCKER_HOST=" + os.Getenv("DOCKER_HOST"),
		"TAITO_CONFIG_OVERRIDE=" + os.Getenv("TAITO_CONFIG_OVERRIDE"),
		commandVariable + "=" + os.Getenv(commandVariable),
	}

	if os.Getenv("taito_db_proxy_host_port") != "" {
		settings = append(settings, "taito_db_proxy_host_port")
	}

	if launch.containerRoot != "" {
		settings = append(settings, "taito_go_host_executable="+launch.executable)
	}

	return settings
}
