package project

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// TestSchemaEnumsMatchValidation compares the enum and keyenum lists of the
// schema tags with the lists that validation uses.
func TestSchemaEnumsMatchValidation(t *testing.T) {
	tag := func(target reflect.Type, field, option string) []string {
		t.Helper()

		structField, found := target.FieldByName(field)

		if !found {
			t.Fatalf("%s has no field %s", target, field)
		}

		for item := range strings.SplitSeq(structField.Tag.Get("schema"), ",") {
			if values, found := strings.CutPrefix(item, option+"="); found {
				return strings.Split(values, "|")
			}
		}

		t.Fatalf("%s.%s has no %s", target, field, option)

		return nil
	}

	suffixes := slices.DeleteFunc(
		slices.Collect(maps.Keys(linkSuffixes)),
		func(suffix string) bool { return suffix == "" },
	)

	for _, test := range []struct {
		name      string
		tag, want []string
	}{
		{"zone.provider", tag(reflect.TypeFor[Zone](), "Provider", "enum"), ZoneProviders},
		{"tools.versions", tag(reflect.TypeFor[Tools](), "Versions", "keyenum"), VersionedTools},
		{"deployments.lifecycle", tag(reflect.TypeFor[Deployments](), "Lifecycle", "keyenum"), lifecycleActions},
		{"workflow step action", tag(reflect.TypeFor[DeploymentStep](), "Action", "enum"), slices.Concat(terraformActions, helmActions, []string{"up", "preview"})},
		{"workflow step compose", tag(reflect.TypeFor[DeploymentStep](), "Compose", "enum"), composeActions},
		{"database dialect", tag(reflect.TypeFor[Database](), "Dialect", "enum"), databaseDialects},
		{"postgresTLS.mode", tag(reflect.TypeFor[PostgresTLS](), "Mode", "enum"), postgresTLSModes},
		{"links envSuffix", tag(reflect.TypeFor[Link](), "EnvSuffix", "enum"), suffixes},
	} {
		if !slices.Equal(
			slices.Sorted(slices.Values(test.tag)),
			slices.Sorted(slices.Values(test.want)),
		) {
			t.Errorf("%s: the schema tag lists %v, validation %v", test.name, test.tag, test.want)
		}
	}
}
