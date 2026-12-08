package database

import (
	"fmt"
	"io"
	"strings"
)

// LocalEndpoint describes an already published Compose database port.
type LocalEndpoint struct {
	Host string `json:"host"`
	Port string `json:"port"`
	Name string `json:"database"`
}

const LoopbackAddress = "127.0.0.1"

func PublishedEndpoint(port, name string) LocalEndpoint {
	return LocalEndpoint{Host: LoopbackAddress, Port: port, Name: name}
}

func (endpoint LocalEndpoint) Write(w io.Writer) error {
	var report strings.Builder

	fmt.Fprintln(&report, "No database proxy required. Just connect with the following details:")
	fmt.Fprintln(&report, "- host:", endpoint.Host)
	fmt.Fprintln(&report, "- port:", endpoint.Port)
	fmt.Fprintln(&report, "- database:", endpoint.Name)
	fmt.Fprintln(&report)
	_, err := io.WriteString(w, report.String())

	return err
}
