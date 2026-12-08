// Package exttest runs Taito CLI extension steps in unit tests.
package exttest

import (
	"bytes"
	"context"

	"github.com/TaitoUnited/taito-cli/pkg/ext"
)

// Run runs a step function against invocation and returns its outputs, as
// taito would read them.
//
// A step reads the secrets that it declares in secretEnv from the
// environment, as Secret.Value does. Give them in invocation.Secrets with
// a Variable, and set that variable with t.Setenv.
func Run(ctx context.Context, step ext.StepFunc, invocation ext.Invocation) ([]ext.Output, error) {
	if invocation.Protocol == 0 {
		invocation.Protocol = ext.ProtocolVersion
	}

	var out bytes.Buffer

	if err := step(ctx, &invocation, ext.NewWriter(&out)); err != nil {
		return nil, err
	}

	return ext.ParseOutputs(&out)
}
