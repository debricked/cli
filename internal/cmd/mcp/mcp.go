package mcp

import (
	"github.com/debricked/cli/internal/auth"
	"github.com/debricked/cli/internal/client"
	"github.com/debricked/cli/internal/cmd/mcp/setup"
	"github.com/debricked/cli/internal/cmd/mcp/start"
	"github.com/debricked/cli/internal/cmd/mcp/status"
	"github.com/debricked/cli/internal/cmd/mcp/uninstall"
	"github.com/debricked/cli/internal/io"
	"github.com/debricked/cli/internal/mcpclient"
	"github.com/debricked/cli/internal/mcpvulnerabilities"
	"github.com/debricked/cli/internal/remediation"
	"github.com/spf13/cobra"
)

// NewMCPCmd creates the parent `mcp` command, grouping MCP related subcommands.
// accessToken is the resolved root-level access token (from --access-token / DEBRICKED_TOKEN).
// authenticator provides a fallback to the CLI's cached login when accessToken is empty.
// debClient and remediator back the vulnerability tools; debClient's host is the Debricked host
// (respects DEBRICKED_URI) the MCP server talks to.
func NewMCPCmd(accessToken *string, authenticator auth.IAuthenticator, debClient client.IDebClient, remediator remediation.IRemediator) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Debricked MCP server.",
		Long:  `Run a Model Context Protocol (MCP) server exposing Debricked functionality.`,
	}
	fs := io.FileSystem{}
	env := mcpclient.NewEnvironment()
	baseURL := debClient.Host()
	vulnerabilities := &mcpvulnerabilities.Service{DebClient: debClient, Remediator: remediator}
	cmd.AddCommand(start.NewStartCmd(accessToken, authenticator, baseURL, vulnerabilities))
	cmd.AddCommand(setup.NewSetupCmd(accessToken, authenticator, baseURL, fs, env))
	cmd.AddCommand(status.NewStatusCmd(fs, env))
	cmd.AddCommand(uninstall.NewUninstallCmd(fs, env))

	return cmd
}
