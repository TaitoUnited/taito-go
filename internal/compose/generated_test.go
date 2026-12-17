package compose

import (
	"strings"
	"testing"
)

func generatedExample() Generated {
	return Generated{
		Services: []Addition{
			{
				Service:     "database",
				Ports:       []Port{{Published: 6000, Target: 5432}},
				Environment: map[string]string{"POSTGRES_DB": "shop", "POSTGRES_USER": "a$b"},
				Secrets:     []ServiceSecret{{Source: "db-password", Target: "db-password"}},
			},
			{
				Service:           "server",
				SecretEnvironment: map[string]string{"API_KEY": "TAITO_SECRET_API_KEY"},
				Secrets: []ServiceSecret{
					{Source: "db-password", Target: "DATABASE_PASSWORD"},
				},
			},
		},
		Secrets: []SecretSource{
			{Name: "api-key", Variable: "TAITO_SECRET_API_KEY"},
			{Name: "db-password", File: "/project/secrets/db-password"},
		},
	}
}

func TestGeneratedYAML(t *testing.T) {
	data, err := generatedExample().YAML("Generated.\nDo not edit.")

	if err != nil {
		t.Fatal(err)
	}

	want := `# Generated.
# Do not edit.
services:
  database:
    ports:
      - 127.0.0.1:6000:5432
    environment:
      POSTGRES_DB: shop
      POSTGRES_USER: a$$b
    secrets:
      - source: db-password
        target: db-password
  server:
    environment:
      API_KEY: ${TAITO_SECRET_API_KEY:-}
    secrets:
      - source: db-password
        target: DATABASE_PASSWORD
secrets:
  api-key:
    environment: TAITO_SECRET_API_KEY
  db-password:
    file: /project/secrets/db-password
`

	if string(data) != want {
		t.Errorf("generated file:\n%s\nwant:\n%s", data, want)
	}
}

func TestGeneratedYAMLQuotesWhatIsNotText(t *testing.T) {
	generated := Generated{Services: []Addition{
		{
			Service:     "database",
			Environment: map[string]string{"POSTGRES_DB": "123", "POSTGRES_USER": "true"},
		},
	}}

	data, err := generated.YAML("")

	if err != nil {
		t.Fatal(err)
	}

	for _, line := range []string{`POSTGRES_DB: "123"`, `POSTGRES_USER: "true"`} {
		if !strings.Contains(string(data), line) {
			t.Errorf("no %s in:\n%s", line, data)
		}
	}
}

func TestOverlap(t *testing.T) {
	setting := func(service string) string { return "compose.services." + service }

	tests := []struct {
		name, file string
		want       []string
	}{
		{
			name: "nothing in common",
			file: "services:\n  database:\n    image: postgres\n    ports: ['8080:80']\n" +
				"  server:\n    environment:\n      OTHER: x\n    secrets: [other]\n" +
				"secrets:\n  other:\n    file: ./other\n",
		},
		{
			name: "a port in the short form",
			file: "services:\n  database:\n    ports: ['127.0.0.1:6000:5432/tcp']\n  server: {}\n",
			want: []string{
				"the service database publishes the port 5432, which compose.services.database publishes too",
			},
		},
		{
			name: "a port in the long form",
			file: "services:\n  database:\n    ports:\n      - target: 5432\n        published: 7000\n  server: {}\n",
			want: []string{"publishes the port 5432"},
		},
		{
			name: "variables as a mapping and as a list",
			file: "services:\n  database:\n    environment:\n      POSTGRES_DB: other\n" +
				"  server:\n    environment:\n      - API_KEY=x\n",
			want: []string{
				"the service database sets the variable POSTGRES_DB",
				"the service server sets the variable API_KEY",
			},
		},
		{
			name: "secret files in the short and the long form",
			file: "services:\n  database:\n    secrets: [db-password]\n" +
				"  server:\n    secrets:\n      - source: other\n        target: /run/secrets/DATABASE_PASSWORD\n",
			want: []string{
				"the service database has the secret file /run/secrets/db-password",
				"the service server has the secret file /run/secrets/DATABASE_PASSWORD",
			},
		},
		{
			name: "a top-level secret",
			file: "services:\n  database: {}\n  server: {}\nsecrets:\n  api-key:\n    file: ./key\n",
			want: []string{"compose.yaml defines the secret api-key"},
		},
		{
			name: "a service that is missing",
			file: "services:\n  database: {}\n",
			want: []string{
				"compose.services.server names the service server, which the Compose files do not define",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			problems, err := generatedExample().Overlap(
				[]File{{Name: "compose.yaml", Data: []byte(test.file)}},
				setting,
			)

			if err != nil {
				t.Fatal(err)
			}

			if len(problems) != len(test.want) {
				t.Fatalf("problems %q, want %d", problems, len(test.want))
			}

			for index, want := range test.want {
				if !strings.Contains(problems[index], want) {
					t.Errorf("problem %q, want %q", problems[index], want)
				}
			}
		})
	}
}

func TestOverlapReadsEveryFile(t *testing.T) {
	problems, err := generatedExample().Overlap([]File{
		{Name: "compose.yaml", Data: []byte("services:\n  database: {}\n")},
		{
			Name: "compose.override.yaml",
			Data: []byte("services:\n  server:\n    environment: {API_KEY: x}\n"),
		},
	}, func(service string) string { return service })

	if err != nil {
		t.Fatal(err)
	}

	if len(problems) != 1 ||
		!strings.HasPrefix(problems[0], "compose.override.yaml: the service server") {
		t.Errorf("problems %q", problems)
	}

	if _, err := generatedExample().Overlap(
		[]File{{Name: "compose.yaml", Data: []byte("services: [")}},
		func(service string) string { return service },
	); err == nil || !strings.Contains(err.Error(), "read the Compose file compose.yaml") {
		t.Errorf("error %v", err)
	}
}
