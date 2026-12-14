package azure

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestServicePrincipalLoginKeepsCredentialsOutOfTraces(t *testing.T) {
	runner := &processtest.Runner{}

	var trace bytes.Buffer

	client := Client{Runner: process.Traced(runner, &trace)}

	if err := client.ServicePrincipalLogin(
		context.Background(),
		"app",
		"s3cret",
		"",
		"tenant",
		"sub",
	); err != nil {
		t.Fatal(err)
	}

	if err := client.ServicePrincipalLogin(
		context.Background(),
		"app",
		"",
		"t0ken",
		"tenant",
		"sub",
	); err != nil {
		t.Fatal(err)
	}

	if strings.Contains(trace.String(), "s3cret") || strings.Contains(trace.String(), "t0ken") {
		t.Fatalf("trace shows a credential:\n%s", trace.String())
	}

	if want := "az login -u app -p '***' --tenant tenant --service-principal"; !strings.Contains(
		trace.String(),
		want,
	) {
		t.Fatalf("trace:\n%s", trace.String())
	}

	if runner.Calls[0].Arguments[5] != "s3cret" {
		t.Fatalf("ran %q", runner.Lines())
	}
}

func TestDatabaseAccessToken(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("az", "account", "get-access-token").
		Returns(`{"accessToken": "tok", "expiresOn": "x"}`)
	token, err := Client{Runner: runner}.DatabaseAccessToken(context.Background())

	if err != nil || token != "tok" {
		t.Fatalf("token %q, %v", token, err)
	}
}

func TestClusterCredentialsReportsDiagnosticsOfADiscardedLog(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("az", "aks", "get-credentials").
		Fails(1, "ERROR: (AuthorizationFailed) no access to resource group rg")

	err := Client{
		Runner: runner,
	}.ClusterCredentials(
		context.Background(),
		Cluster{Name: "c", ResourceGroup: "rg"},
		io.Discard,
	)

	if err == nil || !strings.Contains(err.Error(), "AuthorizationFailed") {
		t.Fatalf("error = %v", err)
	}
}
