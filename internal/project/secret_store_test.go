package project

import "testing"

func TestFileSecretValidation(t *testing.T) {
	for path, valid := range map[string]bool{
		"secrets/local/a.secret": true, "a": true,
		"../a": false, "/etc/a": false, "secrets/../../a": false, "": false,
	} {
		ref := Secret{File: &FileSecret{Path: path}}

		if err := ref.validate("a", nil); (err == nil) != valid {
			t.Errorf("%q: %v", path, err)
		}
	}

	both := Secret{File: &FileSecret{Path: "a"}, Google: &GoogleSecret{Project: "p", Name: "n"}}

	if err := both.validate("a", nil); err == nil {
		t.Error("two providers are valid")
	}

	if (Secret{File: &FileSecret{Path: "a"}}).RemoteStore() != "" || both.RemoteStore() == "" {
		t.Error("RemoteStore")
	}
}

func TestPluginSecretValidation(t *testing.T) {
	for store, valid := range map[string]bool{"files": true, "fixture/files": true, "": false, "a/b/c": false, "Files": false, "-x": false} {
		ref := Secret{Plugin: &PluginSecret{Store: store}}

		if err := ref.validate("a", nil); (err == nil) != valid {
			t.Errorf("%q: %v", store, err)
		}
	}

	ref := Secret{Plugin: &PluginSecret{Store: "files", Name: "two words"}}

	if err := ref.validate("a", nil); err == nil {
		t.Error("a name with whitespace is valid")
	}

	// A plugin store is outside the project: commands need --env for it.
	if (Secret{Plugin: &PluginSecret{Store: "files"}}).RemoteStore() == "" {
		t.Error("a plugin store is not remote")
	}

	if got := (&PluginSecret{Store: "files"}).StoreName("api.key"); got != "api.key" {
		t.Errorf("StoreName = %q", got)
	}
}
