package compose

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func shiftedText(t *testing.T, ports ServicePorts) string {
	t.Helper()

	data, err := yaml.Marshal(&yaml.Node{Kind: yaml.SequenceNode, Content: ports.Entries})

	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func TestShifted(t *testing.T) {
	files := []File{{Name: "compose.yaml", Data: []byte(`
services:
  web:
    ports:
      - "3000:3000"
      - 127.0.0.1:${DEBUG_PORT:-9229}:9229/tcp
      - "9000"
      - "[::1]:${WEB_TLS}:443"
      - "6000-6002:6000-6002"
      - target: 80
        published: "8080"
        host_ip: 127.0.0.1
  worker:
    image: worker
  db:
    ports: ["${DB_PORT}:5432"]
`)}, {Name: "compose.override.yaml", Data: []byte(`
services:
  web:
    ports:
      - "3000:3000"
      - "4000:4000"
  db:
    ports: !override
      - "5433:5432"
`)}}

	got, err := Shifted(files, 200, func(name string) (string, bool) {
		value, set := map[string]string{"WEB_TLS": "8443", "DB_PORT": "5432"}[name]

		return value, set
	})

	if err != nil {
		t.Fatal(err)
	}

	web := `- "3200:3000"
- "127.0.0.1:9429:9229/tcp"
- "9000"
- "[::1]:8643:443"
- "6200-6202:6000-6002"
- target: 80
  published: "8280"
  host_ip: 127.0.0.1
- "4200:4000"
`

	if text := shiftedText(t, got["web"]); text != web {
		t.Errorf("web:\n%s\nwant:\n%s", text, web)
	}

	if got["web"].First != 3200 || len(got["web"].Published) != 8 {
		t.Errorf("web: first %d, published %v", got["web"].First, got["web"].Published)
	}

	// A later file with !override replaces the ports of the earlier ones.
	if text := shiftedText(t, got["db"]); text != "- \"5633:5432\"\n" || got["db"].First != 5633 {
		t.Errorf("db: %s, first %d", text, got["db"].First)
	}

	if _, has := got["worker"]; has {
		t.Error("a service without ports got some")
	}
}

func TestShiftedRefusesWhatTwoStacksCannotShare(t *testing.T) {
	for content, want := range map[string]string{
		"services: {web: {container_name: web}}":     "sets container_name",
		`services: {web: {ports: ["${PORT}:80"]}}`:   "has no value: set the variable PORT",
		`services: {web: {ports: ["${A}${B}:80"]}}`:  "is not a number",
		`services: {web: {ports: ["65500:80"]}}`:     "above 65535",
		`services: {web: {ports: ["${PORT:-}:80"]}}`: "is not a number",
	} {
		_, err := Shifted([]File{{Name: "compose.yaml", Data: []byte(content)}}, 100,
			func(string) (string, bool) { return "", false })

		if err == nil || !strings.Contains(err.Error(), want) ||
			!strings.Contains(err.Error(), "compose.yaml: the service web") {
			t.Errorf("%s: %v", content, err)
		}
	}
}

func TestGeneratedReplacesPorts(t *testing.T) {
	ports, err := Shifted([]File{{Name: "compose.yaml", Data: []byte(
		`services: {db: {ports: ["5432:5432"]}}`,
	)}}, 100, func(string) (string, bool) { return "", false })

	if err != nil {
		t.Fatal(err)
	}

	data, err := Generated{Services: []Addition{{
		Service: "db", Replace: ports["db"].Entries, Ports: []Port{{Published: 6100, Target: 6000}},
	}}}.YAML("header")

	if err != nil {
		t.Fatal(err)
	}

	want := "    ports: !override\n      - \"5532:5432\"\n      - 127.0.0.1:6100:6000\n"

	if !strings.Contains(string(data), want) {
		t.Errorf("generated file:\n%s", data)
	}
}

func TestServiceNetworks(t *testing.T) {
	got, err := ServiceNetworks([]File{{Name: "compose.yaml", Data: []byte(`
services:
  web: {image: web}
  api: {networks: [backend]}
  vpn: {network_mode: host}
  job: {networks: [backend]}
`)}, {Name: "compose.override.yaml", Data: []byte(`
services:
  job:
    networks: !reset []
  cache: {}
`)}})

	want := map[string]ServiceNetwork{
		"web": {}, "api": {Named: true}, "vpn": {Mode: true}, "job": {}, "cache": {},
	}

	if err != nil || len(got) != len(want) {
		t.Fatalf("%+v, %v", got, err)
	}

	for name, network := range want {
		if got[name] != network {
			t.Errorf("%s: %+v, want %+v", name, got[name], network)
		}
	}
}

func TestGeneratedSharesServices(t *testing.T) {
	data, err := Generated{
		Services: []Addition{
			{Service: "db", Off: true},
			{Service: "web", Networks: []string{"default", "taito-shared"}},
		},
		Networks: []ExternalNetwork{{Key: "taito-shared", Name: "shop-shared_default"}},
	}.YAML("header")

	want := "# header\nservices:\n  db:\n    scale: 0\n  web:\n    networks:\n      default: {}\n" +
		"      taito-shared: {}\nnetworks:\n  taito-shared:\n    external: true\n" +
		"    name: shop-shared_default\n"

	if err != nil || string(data) != want {
		t.Errorf("%v\n%s\nwant:\n%s", err, data, want)
	}
}

// A service that gets its ports through an anchor of YAML has ports to
// move too, as have a list and a value that are aliases.
func TestShiftedReadsAnchors(t *testing.T) {
	got, err := Shifted([]File{{Name: "compose.yaml", Data: []byte(`x-base: &base
  image: web
  ports:
    - "3000:3000"
x-ports: &ports
  - "4000:4000"
services:
  web:
    <<: *base
  api:
    <<: [*base]
    ports: *ports
  own:
    <<: *base
    ports:
      - "5000:5000"
`)}}, 100, func(string) (string, bool) { return "", false })

	if err != nil {
		t.Fatal(err)
	}

	for service, first := range map[string]int{"web": 3100, "api": 4100, "own": 5100} {
		if got[service].First != first {
			t.Errorf("%s: first %d, want %d", service, got[service].First, first)
		}
	}
}
