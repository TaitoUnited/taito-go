package ext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestWriterValidatesNames(t *testing.T) {
	writer := NewWriter(&bytes.Buffer{})

	if err := writer.Value("bad name", "x"); err == nil {
		t.Fatal("accepted a name with a space")
	}

	// Values are keyed EXTENSION.NAME; secret names are GROUP.PROPERTY.
	if err := writer.Value("a.b", "x"); err == nil {
		t.Fatal("accepted a value name with a dot")
	}

	if err := writer.Secret("db.password", "random", "x"); err != nil {
		t.Fatal(err)
	}
}

func TestStepsStopOnHangup(t *testing.T) {
	if !slices.Contains(stopSignals, os.Signal(syscall.SIGHUP)) {
		t.Fatalf("stop signals %v", stopSignals)
	}
}

func TestParseOutputs(t *testing.T) {
	outputs, err := ParseOutputs(
		strings.NewReader(
			"{\"type\":\"value\",\"name\":\"a\",\"value\":\"1\"}\n\n{\"type\":\"stop\",\"added\":1}",
		),
	)

	if err != nil || len(outputs) != 2 || outputs[0].Value != "1" || outputs[1].Type != OutputStop {
		t.Fatalf("outputs %+v, %v", outputs, err)
	}

	for _, line := range []string{`{"type":"other"}`, `{"type":"value"}`, `not json`} {
		if _, err := ParseOutputs(strings.NewReader(line)); err == nil {
			t.Errorf("accepted %s", line)
		}
	}
}

func TestReadContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "context.json")

	if err := os.WriteFile(
		path,
		[]byte(`{"protocol":1,"command":"env-apply","args":["a"],"options":{"ci":true},"added":1}`),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	t.Setenv(ContextVariable, path)

	invocation, err := ReadContext()

	if err != nil || invocation.Command != "env-apply" || !invocation.Options.CI ||
		invocation.Args[0] != "a" {
		t.Fatalf("invocation %+v, %v", invocation, err)
	}

	if err := os.WriteFile(path, []byte(`{"protocol":99}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := ReadContext(); err == nil {
		t.Fatal("accepted a newer protocol")
	}
}

func TestRunWritesAndClosesTheOutputFile(t *testing.T) {
	directory := t.TempDir()
	contextFile, outputFile := filepath.Join(
		directory,
		"context.json",
	), filepath.Join(
		directory,
		"output.jsonl",
	)

	if err := os.WriteFile(
		contextFile,
		[]byte(`{"protocol":1,"environment":"dev"}`),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	t.Setenv(ContextVariable, contextFile)
	t.Setenv(OutputVariable, outputFile)

	var writer *Writer

	err := run(
		context.Background(),
		func(_ context.Context, invocation *Invocation, out *Writer) error {
			writer = out
			return out.Value("env", invocation.Environment)
		},
	)

	if err != nil {
		t.Fatal(err)
	}

	if data, _ := os.ReadFile(
		outputFile,
	); string(
		data,
	) != `{"type":"value","name":"env","value":"dev"}`+"\n" {
		t.Fatalf("output %q", data)
	}

	if err := writer.Close(); err == nil {
		t.Fatal("the output file was not closed")
	}
}

type memoryStore map[string][]byte

func (store memoryStore) Read(_ context.Context, request SecretRequest) ([]byte, error) {
	value, ok := store[request.Name]

	if !ok {
		return nil, ErrNotFound
	}

	return value, nil
}

func (store memoryStore) Write(_ context.Context, request SecretRequest, value []byte) error {
	store[request.Name] = value

	return nil
}

func (store memoryStore) Delete(_ context.Context, request SecretRequest) error {
	if _, ok := store[request.Name]; !ok {
		return ErrNotFound
	}

	delete(store, request.Name)

	return nil
}

func TestSecretStoreProtocol(t *testing.T) {
	store := memoryStore{}
	call := func(operation, request string) string {
		t.Helper()

		var out bytes.Buffer

		if err := handleSecretStore(
			context.Background(),
			store,
			operation,
			strings.NewReader(request),
			&out,
		); err != nil {
			t.Fatal(err)
		}

		return strings.TrimSpace(out.String())
	}

	if got := call(OperationRead, `{"name":"a.b"}`); got != `{"found":false}` {
		t.Fatalf("read missing: %s", got)
	}

	if got := call(OperationWrite, `{"name":"a.b","value":"v"}`); got != `{"found":true}` {
		t.Fatalf("write: %s", got)
	}

	if got := call(OperationRead, `{"name":"a.b"}`); got != `{"value":"v","found":true}` {
		t.Fatalf("read: %s", got)
	}

	got := call(OperationWrite, `{"name":"bin","value":"/w==","encoding":"base64"}`)

	if got != `{"found":true}` || !bytes.Equal(store["bin"], []byte{0xff}) {
		t.Fatalf("write binary: %s, %q", got, store["bin"])
	}

	if got := call(
		OperationRead,
		`{"name":"bin"}`,
	); got != `{"value":"/w==","encoding":"base64","found":true}` {
		t.Fatalf("read binary: %s", got)
	}

	if got := call(OperationDelete, `{"name":"a.b"}`); got != `{"found":true}` {
		t.Fatalf("delete: %s", got)
	}

	if err := handleSecretStore(
		context.Background(),
		store,
		"list",
		strings.NewReader(`{}`),
		&bytes.Buffer{},
	); err == nil {
		t.Fatal("accepted an unknown operation")
	}

	if err := handleSecretStore(
		context.Background(),
		store,
		OperationWrite,
		strings.NewReader(`{"value":"x","encoding":"rot13"}`),
		&bytes.Buffer{},
	); err == nil {
		t.Fatal("accepted an unknown encoding")
	}

	failing := failingStore{}

	if err := handleSecretStore(
		context.Background(),
		failing,
		OperationRead,
		strings.NewReader(`{}`),
		&bytes.Buffer{},
	); err == nil {
		t.Fatal("hid a store error")
	}
}

type failingStore struct{ memoryStore }

func (failingStore) Read(context.Context, SecretRequest) ([]byte, error) {
	return nil, errors.New("vault down")
}

func TestLookupSecret(t *testing.T) {
	invocation := Invocation{
		Secrets: []Secret{{Name: "db.password", Variable: "TEST_DB_PASSWORD"}, {Name: "api.key"}},
	}

	t.Setenv("TEST_DB_PASSWORD", "s3cret")

	secret, err := invocation.LookupSecret("db.password")

	if err != nil {
		t.Fatal(err)
	}

	if value, err := secret.Value(); err != nil || value != "s3cret" {
		t.Fatalf("value %q, %v", value, err)
	}

	secret, _ = invocation.LookupSecret("api.key")

	if _, err := secret.Value(); err == nil || !strings.Contains(err.Error(), "secretEnv") {
		t.Fatalf("value of an undeclared secret: %v", err)
	}

	// A declared secret is empty when its variable is, and not fetched
	// without the variable.
	secret = Secret{Name: "api.key", Variable: "TEST_API_KEY"}

	t.Setenv("TEST_API_KEY", "")

	if value, err := secret.Value(); err != nil || value != "" {
		t.Fatalf("empty value %q, %v", value, err)
	}

	if err := os.Unsetenv("TEST_API_KEY"); err != nil {
		t.Fatal(err)
	}

	if _, err := secret.Value(); !errors.Is(err, ErrSecretNotFetched) ||
		!strings.Contains(err.Error(), "TEST_API_KEY") {
		t.Fatalf("value of a secret that was not fetched: %v", err)
	}

	if _, err := invocation.LookupSecret("other"); !errors.Is(err, ErrSecret) {
		t.Fatalf("unknown secret: %v", err)
	}
}

func TestLookupDatabase(t *testing.T) {
	invocation := Invocation{
		Target:    "report",
		Databases: []Database{{Target: "database", Name: "main"}, {Target: "report", Name: "rep"}},
	}

	for target, want := range map[string]string{"": "rep", "database": "main"} {
		if database, err := invocation.LookupDatabase(target); err != nil || database.Name != want {
			t.Errorf("database %q: %+v, %v", target, database, err)
		}
	}

	invocation.Target = "server"

	if database, err := invocation.LookupDatabase(""); err != nil || database.Name != "main" {
		t.Errorf("default database %+v, %v", database, err)
	}

	if _, err := invocation.LookupDatabase("other"); err == nil {
		t.Error("found an unknown database")
	}

	invocation.Databases = invocation.Databases[1:]

	if database, err := invocation.LookupDatabase(""); err != nil || database.Name != "rep" {
		t.Errorf("only database %+v, %v", database, err)
	}

	invocation.Databases = nil

	if _, err := invocation.LookupDatabase(""); err == nil {
		t.Error("found a database in a project without one")
	}
}

func TestSettings(t *testing.T) {
	var invocation Invocation

	data := `{"settings": {"region": "eu", "replicas": 3, "verbose": true, "paths": ["a", "b"]}}`

	if err := json.Unmarshal([]byte(data), &invocation); err != nil {
		t.Fatal(err)
	}

	if value, ok := invocation.Setting("replicas"); !ok || value != 3.0 {
		t.Fatalf("replicas %v %v", value, ok)
	}

	if invocation.StringSetting("region") != "eu" || invocation.StringSetting("replicas") != "" ||
		invocation.StringSetting("x") != "" {
		t.Fatal("string settings")
	}

	if !invocation.BoolSetting("verbose") || invocation.BoolSetting("region") ||
		invocation.BoolSetting("x") {
		t.Fatal("boolean settings")
	}

	if invocation.NumberSetting("replicas") != 3 || invocation.NumberSetting("region") != 0 ||
		invocation.NumberSetting("x") != 0 {
		t.Fatal("number settings")
	}

	if paths := invocation.ListSetting("paths"); !slices.Equal(paths, []string{"a", "b"}) {
		t.Fatalf("paths %q", paths)
	}

	if invocation.ListSetting("region") != nil || invocation.ListSetting("x") != nil {
		t.Fatal("list settings")
	}
}

// TestSecretStoreOperationIsTheLastArgument checks that a provider whose
// manifest gives it arguments finds the operation that taito appends.
func TestSecretStoreOperationIsTheLastArgument(t *testing.T) {
	for args, want := range map[string]string{"provider read": "read", "provider --address x write": "write", "provider": ""} {
		if got := lastArgument(strings.Fields(args)); got != want {
			t.Errorf("lastArgument(%q) = %q; want %q", args, got, want)
		}
	}
}
