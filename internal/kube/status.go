package kube

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/TaitoUnited/taito-go/internal/process"
)

type StatusOptions struct {
	Selector          string
	ResourceMarker    string
	PodMarker         string
	IncludePodDetails bool
	All               bool
	AllNamespaces     bool
}

func ParseStatusOptions(args []string) (StatusOptions, error) {
	var options StatusOptions

	for _, arg := range args {
		switch arg {
		case "--all":
			options.All = true
		case "--all-namespaces":
			options.AllNamespaces = true
		default:
			return StatusOptions{}, fmt.Errorf("unknown Kubernetes status option %q", arg)
		}
	}

	return options, nil
}

// statusTable is one table of the status report.
type statusTable struct {
	title, marker string
	// optional tables need extra cluster support, such as a metrics server,
	// and are left out quietly when they fail.
	optional bool
	args     []string
	text     string
	err      error
}

// Status prints workloads and related resources. The kubectl calls run
// concurrently; the report is printed in a fixed order once all have
// finished. Failed tables other than Pods are reported after the rest.
func (scope Scope) Status(ctx context.Context, options StatusOptions) error {
	all, allNamespaces := options.All, options.AllNamespaces

	var flags []string

	if allNamespaces {
		flags = append(flags, "--all-namespaces")
	}

	flags = append(flags, selectorArgs(options.Selector)...)

	var tables []*statusTable

	add := func(title, marker string, optional bool, args ...string) *statusTable {
		table := &statusTable{title: title, marker: marker, optional: optional, args: args}
		tables = append(tables, table)

		return table
	}

	if all {
		if options.Selector == "" {
			add("Nodes", "", true, "top", "nodes")
		}

		add(
			"Ingress",
			options.ResourceMarker,
			false,
			append([]string{"get", "ingress"}, flags...)...)
		add("Jobs", options.ResourceMarker, false, append([]string{"get", "jobs"}, flags...)...)
	}

	add(
		"Cron jobs",
		options.ResourceMarker,
		false,
		append([]string{"get", "cronjobs"}, flags...)...)
	podArgs := append([]string{"get", "pods"}, flags...)

	if all {
		podArgs = append(podArgs, "-o", "wide")
	}

	pods := add("Pods", options.PodMarker, false, podArgs...)
	// The usage table follows the pod details in the report.
	usage := &statusTable{
		title:    "Resource usage",
		marker:   options.PodMarker,
		optional: true,
		args:     append([]string{"top", "pod"}, flags...),
	}

	var unready, images []string
	var detailsErr error
	var group sync.WaitGroup

	for _, table := range append(slices.Clone(tables), usage) {
		group.Go(func() { table.text, table.err = scope.renderTable(ctx, table, allNamespaces) })
	}

	if options.IncludePodDetails {
		group.Go(func() {
			unready, images, detailsErr = scope.podStatusDetails(
				ctx,
				flags,
				allNamespaces,
				options.PodMarker,
			)
		})
	}

	if all && options.Selector == "" {
		// Streamed while the tables load; it prints before them.
		fmt.Fprintln(scope.Streams.Stdout, "\nNode details")
		// The details are optional, unless taito was interrupted.
		if err := scope.stream(ctx, "describe", "nodes"); process.IsInterrupted(ctx, err) {
			group.Wait()
			return err
		}
	}

	group.Wait()

	var report strings.Builder
	var failures []error

	for _, table := range tables {
		report.WriteString(table.text)

		if table.err != nil && !table.optional && table != pods {
			failures = append(
				failures,
				fmt.Errorf("list Kubernetes %s: %w", strings.ToLower(table.title), table.err),
			)
		}
	}

	if pods.err != nil {
		_, _ = io.WriteString(scope.Streams.Stdout, report.String())
		return fmt.Errorf("list Kubernetes pods: %w", pods.err)
	}

	if detailsErr != nil {
		_, _ = io.WriteString(scope.Streams.Stdout, report.String())
		return detailsErr
	}

	if len(unready) > 0 {
		report.WriteString("\nPods not ready\n" + strings.Join(unready, "\n") + "\n")
	}

	report.WriteString(usage.text)

	if len(images) > 0 {
		report.WriteString("\nImages\n" + strings.Join(images, "\n") + "\n")
	}

	if !all || !allNamespaces {
		report.WriteString("\nMore info\n")

		if !all {
			report.WriteString("See more info with --all.\n")
		}

		if !allNamespaces {
			report.WriteString("See all namespaces with --all-namespaces.\n")
		}
	}

	if _, err := io.WriteString(scope.Streams.Stdout, report.String()); err != nil {
		return err
	}

	return errors.Join(failures...)
}

// renderTable runs the table's kubectl call and formats its output, keeping
// only the header and the rows whose name contains the table's marker.
// Failures carry kubectl's stderr instead of writing it concurrently.
func (scope Scope) renderTable(
	ctx context.Context,
	table *statusTable,
	allNamespaces bool,
) (string, error) {
	output, err := scope.Tool().Output(ctx, table.args...)

	if err != nil {
		return "", err
	}

	text := "\n" + table.title + "\n"

	if table.marker == "" {
		return text + string(output), nil
	}

	nameColumn := 0

	if allNamespaces {
		nameColumn = 1
	}

	var rows strings.Builder

	for line := range strings.SplitSeq(strings.TrimRight(string(output), "\n"), "\n") {
		fields := strings.Fields(line)

		if len(fields) > nameColumn &&
			(fields[nameColumn] == "NAME" || strings.Contains(fields[nameColumn], table.marker)) {
			rows.WriteString(line + "\n")
		}
	}

	return text + rows.String(), nil
}

func (scope Scope) podStatusDetails(
	ctx context.Context,
	flags []string,
	allNamespaces bool,
	marker string,
) (unready, images []string, err error) {
	items, err := scope.pods(ctx, flags...)

	if err != nil {
		return nil, nil, err
	}

	for _, pod := range items {
		if !strings.Contains(pod.Metadata.Name, marker) {
			continue
		}

		for _, condition := range pod.Status.Conditions {
			if condition.Status == "False" && (condition.Type == "PodScheduled" ||
				(condition.Type == "Ready" && condition.Reason != "PodCompleted")) {
				name := pod.Metadata.Name

				if allNamespaces {
					name = pod.Metadata.Namespace + "/" + name
				}

				unready = append(unready, name)

				break
			}
		}

		for _, container := range pod.Spec.Containers {
			if container.Image != "" {
				images = append(images, container.Image)
			}
		}
	}

	slices.Sort(unready)
	slices.Sort(images)

	return unready, slices.Compact(images), nil
}
