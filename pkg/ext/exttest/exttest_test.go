package exttest_test

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/TaitoUnited/taito-go/pkg/ext"
	"github.com/TaitoUnited/taito-go/pkg/ext/exttest"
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

// TestRunDecodesSettings checks that a step gets settings with the types of
// a real run, where they come from JSON.
func TestRunDecodesSettings(t *testing.T) {
	step := func(_ context.Context, invocation *ext.Invocation, _ *ext.Writer) error {
		if replicas, _ := invocation.Setting("replicas"); replicas != 3.0 {
			t.Errorf("replicas = %#v; want float64 3", replicas)
		}

		if paths, _ := invocation.Setting("paths"); !reflect.DeepEqual(paths, []any{"a", "b"}) {
			t.Errorf("paths = %#v; want []any", paths)
		}

		if invocation.NumberSetting("replicas") != 3 ||
			!slices.Equal(invocation.ListSetting("paths"), []string{"a", "b"}) {
			t.Error("typed settings")
		}

		return nil
	}
	settings := map[string]any{"replicas": 3, "paths": []string{"a", "b"}}

	if _, err := exttest.Run(
		context.Background(),
		step,
		ext.Invocation{Settings: settings},
	); err != nil {
		t.Fatal(err)
	}
}
