// Package exttest runs Taito CLI extension steps in unit tests.
package exttest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/TaitoUnited/taito-go/pkg/ext"
)

// Run runs a step function against invocation and returns its outputs, as
// taito would read them.
//
// The step gets invocation as it would from the context file: encoded as
// JSON and decoded again, so Settings have the types of a real run, such as
// float64 for numbers and []any for lists.
//
// A step reads the secrets that it declares in secretEnv from the
// environment, as Secret.Value does. Give them in invocation.Secrets with
// a Variable, and set that variable with t.Setenv.
func Run(ctx context.Context, step ext.StepFunc, invocation ext.Invocation) ([]ext.Output, error) {
	if invocation.Protocol == 0 {
		invocation.Protocol = ext.ProtocolVersion
	}

	data, err := json.Marshal(invocation)

	if err != nil {
		return nil, fmt.Errorf("encode the invocation: %w", err)
	}

	var decoded ext.Invocation

	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, fmt.Errorf("decode the invocation: %w", err)
	}

	var out bytes.Buffer

	if err := step(ctx, &decoded, ext.NewWriter(&out)); err != nil {
		return nil, err
	}

	return ext.ParseOutputs(&out)
}
