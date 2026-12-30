package cli

import (
	"fmt"
	"io"

	"github.com/TaitoUnited/taito-go/internal/kube"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
)

type workloadPlan struct {
	SchemaVersion int           `json:"schemaVersion"`
	ConfigPath    string        `json:"configPath"`
	Environment   string        `json:"environment,omitempty"`
	Directory     string        `json:"directory"`
	Provider      string        `json:"provider"`
	Action        string        `json:"action"`
	Target        string        `json:"target,omitempty"`
	CloudRun      *cloudRunPlan `json:"cloudRun,omitempty"`
	Kubernetes    *kubePlan     `json:"kubernetes,omitempty"`
	// ToolsImage is the image that the tool of the action runs in; it is
	// empty when the tool runs from PATH.
	ToolsImage string `json:"toolsImage,omitempty"`
	// ToolsVariant and ToolsVariantReason are as in processPlan.
	ToolsVariant       string `json:"toolsVariant,omitempty"`
	ToolsVariantReason string `json:"toolsVariantReason,omitempty"`
}

type cloudRunPlan struct {
	Project  string   `json:"project"`
	Region   string   `json:"region"`
	Services []string `json:"services,omitempty"`
	// Job is the job that execute runs, and Image the image that it gets
	// first.
	Job   string `json:"job,omitempty"`
	Image string `json:"image,omitempty"`
}

type kubePlan struct {
	Context       string   `json:"context"`
	Namespace     string   `json:"namespace"`
	Selector      string   `json:"selector"`
	Controller    string   `json:"controller,omitempty"`
	Container     string   `json:"container,omitempty"`
	Index         *int     `json:"index,omitempty"`
	ExplicitIndex bool     `json:"explicitIndex,omitempty"`
	Arguments     []string `json:"arguments,omitempty"`
	AllNamespaces bool     `json:"allNamespaces,omitempty"`
	All           bool     `json:"all,omitempty"`
	// Follow tells whether logs follows new lines.
	Follow *bool `json:"follow,omitempty"`
}

func newWorkloadPlan(config project.Effective, provider, action, target string) workloadPlan {
	return workloadPlan{
		SchemaVersion: 1,
		ConfigPath:    config.Path,
		Environment:   config.Environment,
		Directory:     config.Directory,
		Provider:      provider,
		Action:        action,
		Target:        target,
	}
}

// writeKubernetesPlan prints what a Kubernetes action would do in scope.
// details holds the action's settings; the scope fills in its context and
// namespace.
func (app *App) writeKubernetesPlan(
	config project.Effective,
	scope kube.Scope,
	action, target string,
	details kubePlan,
) error {
	details.Context, details.Namespace = scope.Context, scope.Namespace
	plan := newWorkloadPlan(config, "kubernetes", action, target)
	plan.Kubernetes = &details
	plan.setToolsImage(app.planToolsImage([]process.Command{process.New("", "kubectl")}))

	return app.write(plan, plan.writeText)
}

// writeCloudRunPlan prints what a Cloud Run action would do.
func (app *App) writeCloudRunPlan(
	config project.Effective,
	action, target string,
	details cloudRunPlan,
) error {
	plan := newWorkloadPlan(config, "cloud-run", action, target)
	plan.CloudRun = &details
	plan.setToolsImage(app.planToolsImage([]process.Command{process.New("", "gcloud")}))

	return app.write(plan, plan.writeText)
}

func (plan *workloadPlan) setToolsImage(choice toolsImageChoice) {
	plan.ToolsImage, plan.ToolsVariant, plan.ToolsVariantReason = choice.Image, choice.Variant, choice.Reason
}

func (plan workloadPlan) writeText(out io.Writer) error {
	text := newReport(out)
	text.line("Configuration", plan.ConfigPath)
	text.line("Environment", plan.Environment)
	text.line("Directory", plan.Directory)
	text.line("Action", plan.Provider+" "+plan.Action)

	if plan.ToolsImage != "" {
		text.line(
			"Tools image",
			variantNote(plan.ToolsImage, plan.ToolsVariant, plan.ToolsVariantReason),
		)
	}

	if plan.Target != "" {
		text.line("Target", plan.Target)
	}

	if cloud := plan.CloudRun; cloud != nil {
		text.line("Project", cloud.Project)
		text.line("Region", cloud.Region)

		if cloud.Job != "" {
			text.line("Job", cloud.Job)

			if cloud.Image != "" {
				text.line("Image", cloud.Image)
			}
		} else {
			text.line("Services", fmt.Sprintf("%q", cloud.Services))
		}
	} else if kubernetes := plan.Kubernetes; kubernetes != nil {
		text.line("Context", kubernetes.Context)
		text.line("Namespace", kubernetes.Namespace)
		text.line("Selector", kubernetes.Selector)

		if kubernetes.AllNamespaces {
			text.line("Search", "all namespaces")
		}

		// --all of status asks for more: the plan says so, as its JSON does.
		if kubernetes.All {
			scope := "all: also ingresses and jobs, and the nodes of the pods"

			if kubernetes.Selector == "" {
				scope += ", and the resource usage of the nodes of the cluster"
			}

			text.line("Scope", scope)
		}

		if kubernetes.Index != nil {
			text.line("Pod index", *kubernetes.Index)
		}

		if kubernetes.Controller != "" {
			text.line("Controller", kubernetes.Controller)
		}

		if kubernetes.Container != "" {
			text.line("Container", kubernetes.Container)
		}

		if len(kubernetes.Arguments) != 0 {
			text.line("Arguments", fmt.Sprintf("%q", kubernetes.Arguments))
		}

		if kubernetes.Follow != nil {
			text.line(
				"Follow",
				map[bool]string{true: "new lines, until Ctrl-C", false: "no"}[*kubernetes.Follow],
			)
		}
	}

	return text.flush()
}
