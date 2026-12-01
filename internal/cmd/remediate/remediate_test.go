package remediate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/debricked/cli/internal/cmd/cmderror"
	"github.com/debricked/cli/internal/remediation"
	"github.com/debricked/cli/internal/remediation/source"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
)

type remediatorMock struct {
	result      remediation.Result
	err         error
	options     remediation.Options
	deadline    time.Time
	hasDeadline bool
}

func (m *remediatorMock) Remediate(ctx context.Context, options remediation.Options) (remediation.Result, error) {
	m.options = options
	m.deadline, m.hasDeadline = ctx.Deadline()

	return m.result, m.err
}

func execute(mock *remediatorMock, args ...string) (string, string, error) {
	viper.Reset()
	cmd := NewRemediateCmd(mock)
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err := cmd.Execute()

	return out.String(), errOut.String(), err
}

var plannedResult = remediation.Result{
	Status: remediation.StatusDryRun,
	Targets: []remediation.Target{{
		Recommendation: source.Recommendation{VulnerabilityID: "1", CVE: "CVE-2024-0001", Package: "lodash", CurrentVersion: "4.17.20", FixedVersion: "4.17.21"},
		Manifests:      []string{"package.json"},
	}},
	Skipped: []remediation.Skip{{
		Recommendation: source.Recommendation{Package: "serde", FixedVersion: "1.0.0"},
		Reason:         "unsupported",
	}},
}

func TestNewRemediateCmd(t *testing.T) {
	cmd := NewRemediateCmd(&remediatorMock{})

	for _, flag := range []string{RepositoryFlag, CommitFlag, VulnerabilityFlag, PackageFlag, ExclusionFlag, InclusionFlag, DryRunFlag, JsonFlag, TimeoutFlag} {
		assert.NotNil(t, cmd.Flags().Lookup(flag), flag)
	}
	assert.True(t, cmd.Flags().Lookup(SourceFileFlag).Hidden)
}

func TestRunEPassesOptions(t *testing.T) {
	mock := &remediatorMock{result: plannedResult}

	_, _, err := execute(mock, "repo", "--dry-run", "--package", "lodash", "--vulnerability", "CVE-1", "-r", "org/repo", "-c", "abc")

	assert.NoError(t, err)
	assert.Equal(t, "repo", mock.options.RootPath)
	assert.True(t, mock.options.DryRun)
	assert.Equal(t, []string{"lodash"}, mock.options.Packages)
	assert.Equal(t, []string{"CVE-1"}, mock.options.Vulnerabilities)
	assert.Equal(t, "org/repo", mock.options.Repository)
	assert.Equal(t, "abc", mock.options.Commit)
}

func TestRunEPrintsPlan(t *testing.T) {
	out, errOut, err := execute(&remediatorMock{result: plannedResult}, "--dry-run")

	assert.NoError(t, err)
	assert.Equal(t, "lodash 4.17.20 -> 4.17.21 (CVE-2024-0001)\n * package.json\n", out)
	assert.Contains(t, errOut, "serde 1.0.0: unsupported")
	assert.Contains(t, errOut, "Fixes: 1, files changed: 0, skipped: 1, failed: 0")
	assert.Contains(t, errOut, "Dry run: no files were written")
}

func TestRunEPrintsChangedFiles(t *testing.T) {
	result := plannedResult
	result.Status = remediation.StatusApplied
	result.Changes = []remediation.FileChange{
		{Path: "package-lock.json", Manifest: "package.json", Content: "secret content"},
		{Path: "package.json", Manifest: "package.json", Content: "secret content"},
	}

	out, errOut, err := execute(&remediatorMock{result: result})

	assert.NoError(t, err)
	assert.Contains(t, out, "Changed files:\n  package-lock.json\n  package.json\n")
	assert.Contains(t, errOut, "Files written. Review and commit them")
	assert.NotContains(t, out+errOut, "secret content", "file contents are never printed")
}

func TestRunEFailedExitCodes(t *testing.T) {
	cases := map[string]struct {
		stage remediation.Stage
		code  int
	}{
		"update":   {remediation.StageUpdate, ApplyFailedExitCode},
		"validate": {remediation.StageValidate, ValidationFailedExitCode},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			result := plannedResult
			result.Status = remediation.StatusFailed
			result.Failed = []remediation.Failure{{Manifest: "package.json", Path: "package-lock.json", Stage: c.stage, Reason: "bad"}}

			_, errOut, err := execute(&remediatorMock{result: result})

			var cmdErr cmderror.CommandError
			assert.ErrorAs(t, err, &cmdErr)
			assert.Equal(t, c.code, cmdErr.Code)
			assert.Contains(t, errOut, "package.json (package-lock.json), "+string(c.stage)+": bad")
		})
	}
}

func TestRunEPrintsJson(t *testing.T) {
	out, _, err := execute(&remediatorMock{result: plannedResult}, "--dry-run", "--json")

	assert.NoError(t, err)
	var decoded remediation.Result
	assert.NoError(t, json.Unmarshal([]byte(out), &decoded))
	assert.Equal(t, plannedResult, decoded)
}

func TestRunENoRemediation(t *testing.T) {
	_, _, err := execute(&remediatorMock{result: remediation.Result{Status: remediation.StatusNoRemediation}}, "--dry-run")

	var cmdErr cmderror.CommandError
	assert.ErrorAs(t, err, &cmdErr)
	assert.Equal(t, NoRemediationExitCode, cmdErr.Code)
}

func TestRunEFailure(t *testing.T) {
	_, _, err := execute(&remediatorMock{err: errors.New("boom")}, "--dry-run")

	var cmdErr cmderror.CommandError
	assert.ErrorAs(t, err, &cmdErr)
	assert.Equal(t, FailureExitCode, cmdErr.Code)
	assert.ErrorContains(t, err, "boom")
}

func TestRunETimeout(t *testing.T) {
	mock := &remediatorMock{result: plannedResult}

	_, _, err := execute(mock, "--dry-run", "--timeout", "30")

	assert.NoError(t, err)
	assert.True(t, mock.hasDeadline)
	assert.WithinDuration(t, time.Now().Add(30*time.Second), mock.deadline, 5*time.Second)
}

func TestRunEDefaultTimeout(t *testing.T) {
	mock := &remediatorMock{result: plannedResult}

	_, _, err := execute(mock, "--dry-run")

	assert.NoError(t, err)
	assert.WithinDuration(t, time.Now().Add(DefaultTimeoutSeconds*time.Second), mock.deadline, 5*time.Second)
}

func TestRunENoTimeout(t *testing.T) {
	mock := &remediatorMock{result: plannedResult}

	_, _, err := execute(mock, "--dry-run", "--timeout", "0")

	assert.NoError(t, err)
	assert.False(t, mock.hasDeadline, "0 waits as long as it takes")
}
