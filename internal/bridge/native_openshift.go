package bridge

import (
	"errors"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// The steps of the openshift plugin.

// openshiftAuth authenticates for taito auth, again with --reset.
func (step nativeStep) openshiftAuth() error {
	return step.openshiftAuthenticate(step.hasArg("--reset"))
}

// openshiftAuthenticate logs oc in to the cluster with a certificate, a
// token or a username and password, unless it is logged in already.
func (step nativeStep) openshiftAuthenticate(reset bool) error {
	url := step.getenv("openshift_url")

	if url == "" && step.getenv("kubernetes_name") != "" {
		url = "https://" + step.getenv("kubernetes_name")
	}

	if url == "" {
		return errors.New("set openshift_url or kubernetes_name")
	}

	if !reset {
		if status, err := step.toolOutput(
			"oc",
			"status",
		); err == nil &&
			strings.Contains(status, url) {
			return nil
		}
	}

	certificate, password, token := step.getenv(
		"openshift_certificate_file",
	), step.getenv(
		"openshift_password",
	), step.getenv(
		"openshift_token",
	)

	if certificate == "" && password == "" && token == "" {
		step.println("OPTIONAL: Enter token for token based login.")
		token = step.readHiddenLine()
	}

	switch {
	case certificate != "":
		return step.tool("oc", "login", url, "--certificate-authority="+certificate)
	case token != "":
		// oc takes the token only as an argument (no file or variable), so
		// other local users can see it in the process list while oc runs.
		// It is masked in traces.
		login := process.New("", "oc", "login", url, "--token="+token)
		login.Redact = []string{token}

		return step.run(login)
	default:
		// The password prompt of oc reads one word from a pipe, which
		// would cut passwords with spaces, so it is an argument too, with
		// the same exposure as the token.
		login := process.New(
			"",
			"oc",
			"login",
			url,
			"--username="+step.getenv("openshift_username"),
			"--password="+password,
		)
		login.Redact = []string{password}

		return step.run(login)
	}
}

func (step nativeStep) openshiftPrepare() error {
	step.title()
	step.println("Authenticating")

	return step.openshiftAuthenticate(false)
}
