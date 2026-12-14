package secret

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/gcloud"
	"github.com/TaitoUnited/taito-go/internal/kube"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/pkg/ext"
)

// Store keeps the secrets of a project or zone. A name is GROUP.PROPERTY;
// underscores in GROUP read as dashes. Like the Bash secret plugins, Read
// returns literal values as such and file values base64 encoded, and an
// empty method reads the method stored with the value, where the store keeps
// one. Write takes the plain value or the file contents.
type Store interface {
	Read(ctx context.Context, namespace, name, method string) (string, error)
	Write(ctx context.Context, namespace, name, method string, data []byte) error
	Delete(ctx context.Context, namespace, name string) error
}

// ErrUnsupported is returned by stores that cannot write or delete.
var ErrUnsupported = errors.New("not supported by this secret store")

// ErrNotFound tells that a secret does not exist. It is the sentinel of
// the provider protocol, so that both sides match it with errors.Is.
var ErrNotFound = ext.ErrNotFound

// SplitName splits NAME.PROPERTY. A name without a property is both.
func SplitName(name string) (string, string, error) {
	group, property, split := strings.Cut(strings.ReplaceAll(name, "_", "-"), ".")

	if !split {
		property = group
	}

	if group == "" || property == "" {
		return "", "", fmt.Errorf("invalid secret name %q", name)
	}

	return group, property, nil
}

// IsLiteral reports whether values of method are plain strings rather than
// file contents.
func IsLiteral(method string) bool {
	return method == "" || method == "provided" ||
		strings.HasPrefix(method, "random") || strings.HasPrefix(method, "manual")
}

// Encode formats a stored value like the Bash secret plugins did.
func Encode(value []byte, method string) string {
	if IsLiteral(method) {
		// Bash command substitution dropped trailing newlines.
		return strings.TrimRight(string(value), "\n")
	}

	return base64.StdEncoding.EncodeToString(value)
}

// regenerable reports whether a backup can skip a value because it can be
// generated again.
func regenerable(method string) bool {
	return strings.HasPrefix(method, "random")
}

// KubernetesStore keeps each group as a Secret in the namespace, with the
// method of each property in PROPERTY.METHOD.
type KubernetesStore struct {
	Context string
	Runner  process.Runner
}

func (store KubernetesStore) client(namespace string) Kubernetes {
	return Kubernetes{
		Scope: kube.Scope{Context: store.Context, Namespace: namespace, Runner: store.Runner},
	}
}

func (store KubernetesStore) Read(
	ctx context.Context,
	namespace, name, method string,
) (string, error) {
	group, property, err := SplitName(name)

	if err != nil {
		return "", err
	}

	data, _, err := store.client(namespace).Read(ctx, group)

	if err != nil {
		return "", err
	}

	if method == "" {
		method = string(data[property+".METHOD"])
	}

	return Encode(data[property], method), nil
}

func (store KubernetesStore) Write(
	ctx context.Context,
	namespace, name, method string,
	data []byte,
) error {
	group, property, err := SplitName(name)

	if err != nil {
		return err
	}

	return store.client(namespace).
		Write(ctx, group, map[string][]byte{property: data, property + ".METHOD": []byte(method)}, true)
}

func (store KubernetesStore) Delete(ctx context.Context, namespace, name string) error {
	group, property, err := SplitName(name)

	if err != nil {
		return err
	}

	err = store.client(namespace).deleteKeys(ctx, group, property, property+".METHOD")

	if errors.Is(err, ErrNotFound) {
		// A missing Secret has nothing to delete.
		return nil
	}

	return err
}

// GoogleStore keeps each value in Secret Manager as NAMESPACE_GROUP_PROPERTY.
// Secret Manager IDs do not accept dots, so the methods are not stored.
type GoogleStore struct {
	Project string
	Runner  process.Runner
	// Backup skips values that can be generated again.
	Backup bool
}

func (store GoogleStore) client() Google {
	return Google{Client: gcloud.Client{Runner: store.Runner}, Project: store.Project}
}

func (store GoogleStore) id(namespace, name string) (string, error) {
	group, property, err := SplitName(name)
	return namespace + "_" + group + "_" + property, err
}

func (store GoogleStore) Read(ctx context.Context, namespace, name, method string) (string, error) {
	if strings.HasSuffix(name, ".METHOD") {
		return "", nil
	}

	id, err := store.id(namespace, name)

	if err != nil {
		return "", err
	}

	value, _, err := store.client().Read(ctx, id)

	if err != nil {
		return "", err
	}

	return Encode(value, method), nil
}

func (store GoogleStore) Write(
	ctx context.Context,
	namespace, name, method string,
	data []byte,
) error {
	id, err := store.id(namespace, name)

	if err != nil || store.Backup && regenerable(method) {
		return err
	}

	return store.client().Write(ctx, id, data, true)
}

func (store GoogleStore) Delete(ctx context.Context, namespace, name string) error {
	id, err := store.id(namespace, name)

	if err != nil {
		return err
	}

	return store.client().Delete(ctx, id)
}

// AWSStore keeps values in Secrets Manager or the SSM Parameter Store, file
// values base64 encoded.
type AWSStore struct {
	Location string
	Client   AWS
	// Backup skips values that can be generated again.
	Backup bool
	// Fallback is the namespace to read when a value is missing, the shared
	// devops namespace in CI.
	Fallback string
}

func (store AWSStore) key(namespace, name string) (string, error) {
	group, property, err := SplitName(name)
	return awsKey(store.Location, namespace, group, property), err
}

func (store AWSStore) Read(ctx context.Context, namespace, name, method string) (string, error) {
	key, err := store.key(namespace, name)

	if err != nil {
		return "", err
	}

	value, err := store.Client.Read(ctx, key)

	if err == nil && value == "" && store.Fallback != "" && namespace != store.Fallback {
		return store.Read(ctx, store.Fallback, name, method)
	}

	return value, err
}

func (store AWSStore) Write(
	ctx context.Context,
	namespace, name, method string,
	data []byte,
) error {
	key, err := store.key(namespace, name)

	if err != nil || store.Backup && regenerable(method) {
		return err
	}

	return store.Client.Write(ctx, key, method, Encode(data, method))
}

func (store AWSStore) Delete(ctx context.Context, namespace, name string) error {
	key, err := store.key(namespace, name)

	if err != nil {
		return err
	}

	return store.Client.DeleteWithMethod(ctx, key)
}

// FileStore keeps the values of an environment as files in
// Directory/ENV, and a copy of the changed ones in Directory/changed/ENV,
// for Docker Compose.
type FileStore struct {
	Directory string
	Env       string
	// Fetch copies a value from the remote host of the environment to file
	// before it is read, when the environment has one. It leaves file
	// alone when the host has no such value; any error fails the read.
	Fetch func(ctx context.Context, name, file string) error
}

// file returns the file name of the secret name.
func (FileStore) file(name string) (string, error) {
	group, property, err := SplitName(name)

	if err != nil {
		return "", err
	}

	base := group + "." + property

	return base, checkFileName(base)
}

func (store FileStore) Read(ctx context.Context, _, name, method string) (string, error) {
	base, err := store.file(name)

	if err != nil {
		return "", err
	}

	directory := filepath.Join(store.Directory, store.Env)

	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", err
	}

	file := filepath.Join(directory, base)

	if store.Fetch != nil {
		if err := store.Fetch(ctx, base, file); err != nil {
			return "", fmt.Errorf("fetch secret %s from the host: %w", name, err)
		}
	}

	data, err := os.ReadFile(file)

	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}

	if err != nil {
		return "", err
	}

	return Encode(data, method), nil
}

// directories returns the directory of the values and that of the copies
// of the changed ones.
func (store FileStore) directories() []string {
	return []string{
		filepath.Join(store.Directory, store.Env),
		filepath.Join(store.Directory, "changed", store.Env),
	}
}

func (store FileStore) Write(_ context.Context, _, name, _ string, data []byte) error {
	base, err := store.file(name)

	if err != nil {
		return err
	}

	for _, directory := range store.directories() {
		if err := WriteFile(directory, base, func(out io.Writer) error {
			_, err := out.Write(data)
			return err
		}); err != nil {
			return err
		}
	}

	return nil
}

// Delete removes the value and its copy as a changed value, which Docker
// Compose would otherwise still get.
func (store FileStore) Delete(_ context.Context, _, name string) error {
	base, err := store.file(name)

	if err != nil {
		return err
	}

	for _, directory := range store.directories() {
		if err := os.Remove(
			filepath.Join(directory, base),
		); err != nil &&
			!errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	return nil
}

// AzureStore provides only the database access token: Key Vault storage was
// never implemented.
type AzureStore struct {
	Token func(ctx context.Context) (string, error)
}

func (store AzureStore) Read(ctx context.Context, _, name, _ string) (string, error) {
	group, property, err := SplitName(name)

	if err != nil {
		return "", err
	}

	if group+"."+property != "azure-access-token.ossRdbms" {
		return "", nil
	}

	return store.Token(ctx)
}

func (AzureStore) Write(context.Context, string, string, string, []byte) error {
	return ErrUnsupported
}

func (AzureStore) Delete(context.Context, string, string) error {
	return ErrUnsupported
}
