package ops

import (
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/project"
)

func TestHelmReportsAnUnknownReleaseBeforeTheCluster(t *testing.T) {
	config := project.Effective{Path: "taito.yaml"}

	_, err := HelmHistory(config, "app")

	if err == nil || !strings.Contains(err.Error(), `configure Helm release "app"`) {
		t.Fatalf("no releases: %v", err)
	}

	config = fixture()

	_, err = HelmHistory(config, "nope")

	if err == nil || !strings.Contains(err.Error(), `configure Helm release "nope"`) || !strings.Contains(err.Error(), "(configured: app)") {
		t.Fatalf("unknown release: %v", err)
	}

	config.Kubernetes = nil

	_, err = HelmHistory(config, "app")

	if err == nil || !strings.Contains(err.Error(), "kubernetes.context") {
		t.Fatalf("no cluster: %v", err)
	}
}
