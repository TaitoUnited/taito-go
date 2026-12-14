package bridge

import (
	"cmp"
	"slices"
	"strings"
)

// The target and environment matching of the steps.

// listed reports whether word is one of the space-separated words of list,
// so that api does not match api-v2.
func listed(list, word string) bool {
	return slices.Contains(strings.Fields(list), word)
}

// targetOfType reports whether the current target is listed in the
// taito_TYPEs setting of any of types.
func (step nativeStep) targetOfType(types ...string) bool {
	return step.isTargetOfType(step.getenv("taito_target"), types...)
}

// isTargetOfType reports whether target is listed in the taito_TYPEs
// setting of any of types.
func (step nativeStep) isTargetOfType(target string, types ...string) bool {
	if target == "" {
		return false
	}

	return slices.ContainsFunc(
		types,
		func(kind string) bool { return listed(step.getenv("taito_"+kind+"s"), target) },
	)
}

// inTargets reports whether target is one of taito_targets.
func (step nativeStep) inTargets(target string) bool {
	return listed(step.getenv("taito_targets"), target)
}

// targetDatabases are the target, or every database without a target.
func targetDatabases(getenv func(string) string) []string {
	return strings.Fields(cmp.Or(getenv("taito_target"), getenv("taito_databases")))
}

// environmentBase is env without a suffix such as -eu in prod-eu.
func environmentBase(env string) string {
	base, _, _ := strings.Cut(env, "-")
	return base
}

// productionLike matches the stag, canary and prod environments, also with
// a suffix such as prod-eu.
func productionLike(env string) bool {
	return slices.Contains([]string{"stag", "canary", "prod"}, environmentBase(env))
}

// ofType applies to targets of types, like taito::skip_if_not.
func ofType(types ...string) func(nativeStep) bool {
	return func(step nativeStep) bool { return step.targetOfType(types...) }
}

// noTargetOrOfType applies without a target and to targets of types.
func noTargetOrOfType(types ...string) func(nativeStep) bool {
	return func(step nativeStep) bool { return step.getenv("taito_target") == "" || step.targetOfType(types...) }
}
