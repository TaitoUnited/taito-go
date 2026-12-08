package exttest_test

import (
	"context"
	"slices"
	"testing"

	"github.com/TaitoUnited/taito-cli/pkg/ext"
	"github.com/TaitoUnited/taito-cli/pkg/ext/exttest"
)

func TestRun(t *testing.T) {
	step := func(_ context.Context, invocation *ext.Invocation, out *ext.Writer) error {
		if invocation.Protocol != ext.ProtocolVersion {
			t.Errorf("protocol %d", invocation.Protocol)
		}

		if err := out.Value("greeting", "hello "+invocation.Environment); err != nil {
			return err
		}

		if err := out.Secret("db.password", "random", "s3cret"); err != nil {
			return err
		}

		return out.Stop()
	}
	outputs, err := exttest.Run(context.Background(), step, ext.Invocation{Environment: "dev"})

	if err != nil {
		t.Fatal(err)
	}

	want := []ext.Output{
		{Type: ext.OutputValue, Name: "greeting", Value: "hello dev"},
		{Type: ext.OutputSecret, Name: "db.password", Method: "random", Value: "s3cret"},
		{Type: ext.OutputStop},
	}

	if !slices.Equal(outputs, want) {
		t.Fatalf("outputs %+v", outputs)
	}
}
