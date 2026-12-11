package project

import "testing"

func TestFileSecretValidation(t *testing.T) {
	for path, valid := range map[string]bool{
		"secrets/local/a.secret": true, "a": true,
		"../a": false, "/etc/a": false, "secrets/../../a": false, "": false,
	} {
		ref := Secret{File: &FileSecret{Path: path}}

		if err := ref.validate("a"); (err == nil) != valid {
			t.Errorf("%q: %v", path, err)
		}
	}

	both := Secret{File: &FileSecret{Path: "a"}, Google: &GoogleSecret{Project: "p", Name: "n"}}

	if err := both.validate("a"); err == nil {
		t.Error("two providers are valid")
	}

	if (Secret{File: &FileSecret{Path: "a"}}).RemoteStore() != "" || both.RemoteStore() == "" {
		t.Error("RemoteStore")
	}
}
