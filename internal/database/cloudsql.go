package database

import (
	"fmt"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/workload"
)

const CloudSQLReadyMessage = "ready for new connections"

type CloudSQLProxy struct {
	Project         string
	Region          string
	Instance        string
	Port            string
	Address         string
	CredentialsFile string
	Options         []string
	Directory       string
}

func (proxy CloudSQLProxy) Command() (process.Command, error) {
	if proxy.Project == "" || proxy.Region == "" || proxy.Instance == "" {
		return process.Command{}, fmt.Errorf(
			"configure a project, region, and instance for the Cloud SQL proxy",
		)
	}

	port, err := workload.ParseTCPPort(proxy.Port)

	if err != nil {
		return process.Command{}, err
	}

	args := append([]string{}, proxy.Options...)
	args = append(args, "--address", proxy.Address, "--port", port)

	if proxy.CredentialsFile != "" {
		args = append(args, "--credentials-file", proxy.CredentialsFile)
	}

	args = append(args, proxy.Project+":"+proxy.Region+":"+proxy.Instance)

	return process.New(proxy.Directory, "cloud-sql-proxy").With(args...), nil
}
