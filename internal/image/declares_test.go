package image

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBakeDeclares(t *testing.T) {
	for _, test := range []struct {
		file, content string
		want          bool
	}{
		{"docker-bake.hcl", "variable \"TAG\" {\n}\n", true},
		{"docker-bake.hcl", "  variable TAG {\n", true},
		{"docker-bake.hcl", "# variable \"TAG\" {}\nvariable \"TAGS\" {}\n", false},
		{"docker-bake.json", `{"variable": {"TAG": {"default": "dev"}}}`, true},
		{"docker-bake.json", `{"variable": {"OTHER": {}}}`, false},
		{"compose.yaml", "services:\n  web:\n    image: web:${TAG:-dev}\n", true},
		{"compose.yaml", "services:\n  web:\n    image: web:${TAGS}\n", false},
	} {
		path := filepath.Join(t.TempDir(), test.file)

		if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
			t.Fatal(err)
		}

		if got, err := BakeDeclares(path, "TAG"); err != nil || got != test.want {
			t.Errorf("%s %q: got %v, %v; want %v", test.file, test.content, got, err, test.want)
		}
	}
}
