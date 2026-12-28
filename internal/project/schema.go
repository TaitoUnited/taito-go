package project

import (
	"reflect"
	"regexp"
	"slices"

	"github.com/TaitoUnited/taito-go/internal/compose"
	"github.com/TaitoUnited/taito-go/internal/database"
)

// The functions below describe taito.yaml for the documentation and the
// JSON Schema that internal/docgen generates. Fields carry their rules in
// schema struct tags: required, enum=A|B, pattern=NAME, keys=NAME,
// keyenum=A|B, values=NAME, items=NAME, min=N, max=N, minItems=N,
// maxLength=N, unique, format=NAME, short (the struct may also be given as
// this string field) and, on inline fields, require=FIELD|FIELD. The
// default tag describes the value that applies when the field is not set.

// ConfigType returns the type that taito.yaml decodes into, without its
// environments section.
func ConfigType() reflect.Type { return reflect.TypeFor[config]() }

// EnvironmentPluginType returns the type of the entries of
// environments.ENV.plugins.
func EnvironmentPluginType() reflect.Type { return reflect.TypeFor[pluginOverride]() }

// RootOnly lists the top-level keys of taito.yaml that environments cannot
// set.
func RootOnly() []string { return slices.Clone(rootOnly) }

// Patterns returns the expressions that validation checks names with, by
// the pattern names of schema tags.
func Patterns() map[string]*regexp.Regexp {
	return map[string]*regexp.Regexp{
		"name":            namePattern,
		"taskReference":   taskReference,
		"platform":        taskPlatform,
		"duration":        taskDuration,
		"branch":          branchPattern,
		"environment":     environmentKey,
		"variable":        environmentVariableName,
		"projectVariable": variableReference,
		"backendSetting":  backendSetting,
		"dnsLabel":        dnsLabel,
		"composeProject":  composeProjectName,
		"composeHost":     composeHostPattern,
		"hostPath":        hostPathPattern,
		"registryServer":  compose.RegistryServerPattern,
		"secretGroup":     compose.SecretGroupPattern,
		"zone":            zoneName,
		"sshDestination":  sshDestination,
		"pluginStore":     pluginStorePattern,
		"locale":          database.LocalePattern,
	}
}
