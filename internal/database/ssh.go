package database

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/workload"
)

// SSHTunnelOptions are the ssh options of an SSH tunnel: process.SSHOptions,
// with BatchMode and ConnectTimeout, so that ssh never asks anything and
// host keys are checked as always, and those of a long-running forward.
// ExitOnForwardFailure makes ssh exit when it cannot listen on the local
// port, the keepalives make it exit when the server goes away, and
// ControlPath=none keeps it off a shared connection, whose forwards would
// outlive the tunnel.
var SSHTunnelOptions = slices.Concat(process.SSHOptions, []string{
	"-o", "ExitOnForwardFailure=yes",
	"-o", "ServerAliveInterval=15",
	"-o", "ServerAliveCountMax=3",
	"-o", "ControlPath=none",
})

// SSHTunnel forwards a database through an SSH server: ssh listens on
// Address and Port of this computer and connects to Host and HostPort of
// the database as Server sees them.
type SSHTunnel struct {
	Server    string
	Address   string
	Port      string
	Host      string
	HostPort  int
	Directory string
}

// Command returns the ssh command of the tunnel. It runs no remote command
// (-N) and runs until it is stopped.
func (tunnel SSHTunnel) Command() (process.Command, error) {
	if tunnel.Server == "" || strings.HasPrefix(tunnel.Server, "-") {
		return process.Command{}, errors.New(
			"configure an SSH server as [USER@]HOST for the SSH proxy",
		)
	}

	port, err := workload.ParseTCPPort(tunnel.Port)

	if err != nil {
		return process.Command{}, err
	}

	if tunnel.HostPort < 1 || tunnel.HostPort > workload.MaxTCPPort {
		return process.Command{}, fmt.Errorf(
			"configure a database port from 1 to %d for the SSH proxy",
			workload.MaxTCPPort,
		)
	}

	forward := strings.Join(
		[]string{
			bracketed(tunnel.Address),
			port,
			bracketed(tunnel.Host),
			strconv.Itoa(tunnel.HostPort),
		},
		":",
	)
	args := slices.Concat(
		[]string{"ssh", "-N"},
		SSHTunnelOptions,
		[]string{"-L", forward, tunnel.Server},
	)

	return process.New(tunnel.Directory, args...), nil
}

// bracketed puts an IPv6 address in brackets, as ssh -L needs it.
func bracketed(host string) string {
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		return "[" + host + "]"
	}

	return host
}
