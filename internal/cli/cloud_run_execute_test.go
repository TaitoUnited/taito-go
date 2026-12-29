package cli

import (
	"fmt"
	"strings"
	"testing"
)

const jobConfig = `version: 1
images:
  server:
    repository: registry.example.com/shop/server
cloudRun:
  project: p
  region: r
  jobs:
    migrate:
      name: shop-migrate
      image: server
    plain:
      name: shop-plain
environments:
  dev: {}
`

func TestCloudRunExecutePlansTheJobAndItsImage(t *testing.T) {
	plan := invoke(t, jobConfig,
		"cloud-run", "execute", "--env", "dev", "--image-tag", "abc", "--plan", "migrate")

	if plan.err != nil || len(plan.runner.Calls) != 0 ||
		!strings.Contains(plan.stdout, "shop-migrate") ||
		!strings.Contains(plan.stdout, "registry.example.com/shop/server:abc") {
		t.Fatalf("plan: %v\n%s", plan.err, plan.stdout)
	}

	for name, args := range map[string][]string{
		"unknown job":      {"cloud-run", "execute", "--env", "dev", "--plan", "other"},
		"job has no image": {"cloud-run", "execute", "--env", "dev", "--image-tag", "abc", "--plan", "plain"},
		"no environment":   {"cloud-run", "execute", "--plan", "migrate"},
	} {
		if out := invoke(t, jobConfig, args...); out.err == nil {
			t.Fatalf("%s was accepted:\n%s", name, out.stdout)
		}
	}
}

func TestConfigValidateChecksTheImageOfAJob(t *testing.T) {
	for change, want := range map[string]string{
		"image: server\n    plain": "",
		"image: sevrer\n    plain": `names "sevrer", which is not an entry of images`,
	} {
		config := strings.Replace(jobConfig, "image: server\n    plain", change, 1)
		out := invoke(t, config, "config", "validate")

		if want == "" && out.err != nil ||
			want != "" && !strings.Contains(out.stdout+out.stderr+fmt.Sprint(out.err), want) {
			t.Fatalf("%q: %v\n%s%s", change, out.err, out.stdout, out.stderr)
		}
	}

	bare := strings.Replace(
		jobConfig,
		"repository: registry.example.com/shop/server",
		"bakeFile: b.hcl\n    bakeTarget: x",
		1,
	)

	if out := invoke(t, bare, "config", "validate"); !strings.Contains(
		out.stdout+out.stderr+fmt.Sprint(out.err), "which has no repository",
	) {
		t.Fatalf("no repository: %v\n%s%s", out.err, out.stdout, out.stderr)
	}
}
