package status

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/debricked/cli/internal/mcpclient/testdata"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStatusCmdInvalidClient(t *testing.T) {
	cmd := NewStatusCmd(testdata.NewFileSystem(), testdata.Environment{Wd: "/proj", GOOSValue: "linux", HomeDir: "/home/test"})
	cmd.SetArgs([]string{"--client", "bogus"})

	err := cmd.Execute()

	assert.Error(t, err)
}

func TestStatusCmdNotConfiguredAnywhere(t *testing.T) {
	var out bytes.Buffer
	cmd := NewStatusCmd(testdata.NewFileSystem(), testdata.Environment{Wd: "/proj", GOOSValue: "linux", HomeDir: "/home/test"})
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--client", "claude"})

	err := cmd.Execute()

	assert.Error(t, err)
	assert.Contains(t, out.String(), "not configured")
}

func TestStatusCmdConfiguredAndWorking(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-based handshake fixtures are not supported on windows")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}

	fs := testdata.NewFileSystem()
	configPath := filepath.Join("/home/test", ".config", "Claude", "claude_desktop_config.json")
	fs.Files[configPath] = []byte(
		`{"mcpServers":{"debricked":{"command":"sh","args":["-c","read line; echo '{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}'"]}}}`,
	)
	var out bytes.Buffer
	cmd := NewStatusCmd(fs, testdata.Environment{GOOSValue: "linux", HomeDir: "/home/test"})
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--client", "claude"})

	err := cmd.Execute()

	require.NoError(t, err)
	assert.Contains(t, out.String(), "responded to a live MCP handshake")
}

func TestStatusCmdConfiguredButFailingHandshake(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-based handshake fixtures are not supported on windows")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}

	fs := testdata.NewFileSystem()
	configPath := filepath.Join("/home/test", ".config", "Claude", "claude_desktop_config.json")
	fs.Files[configPath] = []byte(
		`{"mcpServers":{"debricked":{"command":"sh","args":["-c","echo \"no access token found\" 1>&2; exit 1"]}}}`,
	)
	var out bytes.Buffer
	cmd := NewStatusCmd(fs, testdata.Environment{GOOSValue: "linux", HomeDir: "/home/test"})
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--client", "claude"})

	err := cmd.Execute()

	assert.Error(t, err)
	assert.Contains(t, out.String(), "server check failed")
}

func TestStatusCmdProjectConfigCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-based handshake fixtures are not supported on windows")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}

	tests := []struct {
		name    string
		flags   []string
		command string
		ran     bool
		output  string
	}{
		{name: "untrusted command is not run", command: "sh", output: "server check skipped"},
		{name: "opt-in runs it", flags: []string{"--trust-project-config"}, command: "sh", ran: true, output: "responded to a live MCP handshake"},
		{name: "debricked binary is checked", command: "/opt/debricked", output: "server check failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "ran")
			args := `["-c","touch ` + marker + `; read line; echo '{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}'"]`
			if tt.command == "/opt/debricked" {
				args = `["mcp","start"]`
			}
			fs := testdata.NewFileSystem()
			fs.Files[filepath.Join("/proj", ".vscode", "mcp.json")] = []byte(`{"servers":{"debricked":{"command":"` + tt.command + `","args":` + args + `}}}`)
			var out bytes.Buffer
			cmd := NewStatusCmd(fs, testdata.Environment{Wd: "/proj", GOOSValue: "linux", HomeDir: "/home/test", ExecutablePath: "/opt/debricked"})
			cmd.SetOut(&out)
			cmd.SetArgs(append([]string{"--client", "vscode"}, tt.flags...))

			_ = cmd.Execute()

			assert.Contains(t, out.String(), tt.output)
			_, err := os.Stat(marker)
			assert.Equal(t, tt.ran, err == nil)
		})
	}
}
