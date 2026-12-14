package bridge

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/TaitoUnited/taito-go/internal/render"
)

// terraformWorkspace is a Terraform module of a project.
type terraformWorkspace struct {
	// Directory is the Terraform module directory. Paths passed to
	// Terraform stay relative to it.
	Directory   string
	ProjectRoot string
	Module      string
	Provider    string
	// Lookup reads the variables of the templates.
	Lookup func(string) (string, bool)
}

// at resolves a path relative to the module directory.
func (workspace terraformWorkspace) at(path string) string {
	return filepath.Join(workspace.Directory, path)
}

// backendConfig renders the backend settings into the state directory and
// returns their path relative to the module directory.
func (workspace terraformWorkspace) backendConfig(stateDirectory string) (string, error) {
	if err := os.MkdirAll(workspace.at(stateDirectory), 0755); err != nil {
		return "", fmt.Errorf("prepare Terraform state directory: %w", err)
	}

	destination := filepath.Join(stateDirectory, "backend.tfvars")
	template := filepath.Join("templates", "backend.tfvars")
	available, err := regularFile(workspace.at(template))

	if err != nil {
		return "", err
	}

	if available {
		return destination, render.Template(
			workspace.at(template),
			workspace.at(destination),
			render.TemplateOptions{Strict: true, Lookup: workspace.Lookup},
		)
	}

	template = filepath.Join("..", workspace.Provider, "templates", "backend.tfvars")
	available, err = regularFile(workspace.at(template))

	if err != nil {
		return "", err
	}

	if available {
		options := render.TemplateOptions{
			ReplaceFirst: workspace.Provider,
			Replacement:  workspace.Module,
			Strict:       true,
			Lookup:       workspace.Lookup,
		}

		return destination, render.Template(
			workspace.at(template),
			workspace.at(destination),
			options,
		)
	}

	common := "../common/backend.tf"
	available, err = regularFile(workspace.at(common))

	if available {
		return common, nil
	}

	return "", err
}

func regularFile(path string) (bool, error) {
	info, err := os.Stat(path)

	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("inspect Terraform template %q: %w", path, err)
	}

	return info.Mode().IsRegular(), nil
}

func (workspace terraformWorkspace) lock() (*os.File, error) {
	home := os.Getenv("taito_home_path")

	if home == "" {
		var err error

		home, err = os.UserHomeDir()

		if err != nil {
			return nil, fmt.Errorf("locate Taito home: %w", err)
		}
	}

	directory := filepath.Join(home, ".taito", "tmp")

	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, fmt.Errorf("prepare Terraform lock directory: %w", err)
	}

	root := os.Getenv("taito_host_project_path")

	if root == "" {
		root = workspace.ProjectRoot
	}

	digest := sha256.Sum256([]byte(filepath.Clean(root)))
	path := filepath.Join(directory, fmt.Sprintf("terraform-%x.lock", digest[:16]))
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)

	if err != nil {
		return nil, fmt.Errorf("open Terraform workspace lock: %w", err)
	}

	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		file.Close()
		return nil, fmt.Errorf("acquire Terraform workspace lock: %w", err)
	}

	return file, nil
}
