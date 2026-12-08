package remediate

import (
	"bytes"
	"errors"
	"testing"

	"github.com/debricked/cli/internal/cmd/cmderror"
	"github.com/debricked/cli/internal/remediation"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
)

type remediatorMock struct {
	options remediation.Options
	result  remediation.Result
	err     error
}

func (m *remediatorMock) Remediate(options remediation.Options) (remediation.Result, error) {
	m.options = options

	return m.result, m.err
}

var appliedResult = remediation.Result{
	Repository:    "acme/app",
	RequestID:     "abc123",
	PullRequestID: 123,
	Status:        "STARTED",
	Fixes:         []remediation.Fix{{CVE: "CVE-2021-23337", Package: "lodash", CurrentVersion: "4.17.20", FixedVersion: "4.17.21"}},
	UpdatedFiles:  []string{"package.json", "package-lock.json"},
}

func execute(remediator remediation.IRemediator, args ...string) (string, error) {
	viper.Reset()
	repository, requestID, cves, jsonPrint = "", "", []string{}, false
	cmd := NewRemediateCmd(remediator)
	out := &bytes.Buffer{}
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetArgs(args)
	err := cmd.Execute()

	return out.String(), err
}

func TestRemediate(t *testing.T) {
	remediator := &remediatorMock{result: appliedResult}

	out, err := execute(remediator, "repo", "-r", "acme/app", "--request-id", "abc123", "--cve", "CVE-2021-23337,CVE-2021-1", "--cve", "CVE-2022-2")

	assert.NoError(t, err)
	assert.Equal(t, remediation.Options{
		RootPath:   "repo",
		Repository: "acme/app",
		RequestID:  "abc123",
		CVEs:       []string{"CVE-2021-23337", "CVE-2021-1", "CVE-2022-2"},
	}, remediator.options)
	assert.Equal(t, `lodash 4.17.20 -> 4.17.21 (CVE-2021-23337)
Updated files:
  package.json
  package-lock.json
PR #123 created in backend
Review the changes, then commit and push them, or discard them with git checkout
`, out)
}

func TestRemediateJson(t *testing.T) {
	out, err := execute(&remediatorMock{result: appliedResult}, "--request-id", "abc123", "--json")

	assert.NoError(t, err)
	assert.Contains(t, out, `"pullRequestId":123`)
	assert.Contains(t, out, `"updatedFiles":["package.json","package-lock.json"]`)
}

func TestRemediateNothingToUpdate(t *testing.T) {
	out, err := execute(&remediatorMock{result: remediation.Result{PullRequestID: 7}}, "--request-id", "abc123")

	assert.NoError(t, err)
	assert.Equal(t, "No files to update\nPR #7 created in backend\n", out)
}

func TestRemediateNeedsARequestID(t *testing.T) {
	remediator := &remediatorMock{}

	_, err := execute(remediator, "-r", "acme/app")

	assert.ErrorContains(t, err, `required flag(s) "request-id" not set`)
	assert.Equal(t, remediation.Options{}, remediator.options)
}

func TestRemediateError(t *testing.T) {
	_, err := execute(&remediatorMock{err: remediation.ErrUncommitted}, "--request-id", "abc123")

	var cmdErr cmderror.CommandError
	assert.ErrorAs(t, err, &cmdErr)
	assert.Equal(t, FailureExitCode, cmdErr.Code)
	assert.True(t, errors.Is(err, remediation.ErrUncommitted))
}
