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
	Repository:         "acme/app",
	PullRequestID:      42,
	RecommendedVersion: "4.17.21",
	CommitMessage:      "chore: bump lodash to 4.17.21 to fix CVE-2021-23337",
	UpdatedFiles:       []string{"package.json", "package-lock.json"},
}

func execute(remediator remediation.IRemediator, args ...string) (string, error) {
	viper.Reset()
	repository, cves, all, jsonPrint = "", []string{}, false, false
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

	out, err := execute(remediator, "repo", "-r", "acme/app", "-b", "release/1.x", "--cve", "CVE-2021-23337,CVE-2021-1", "--cve", "CVE-2022-2")

	assert.NoError(t, err)
	assert.Equal(t, remediation.Options{
		RootPath:   "repo",
		Repository: "acme/app",
		CVEs:       []string{"CVE-2021-23337", "CVE-2021-1", "CVE-2022-2"},
		Branch:     "release/1.x",
	}, remediator.options)
	assert.Equal(t, `Recommended version: 4.17.21
Updated files:
  package.json
  package-lock.json
PR #42 created in backend
Review the changes, then commit and push them, or discard them with git checkout
Suggested commit message:

chore: bump lodash to 4.17.21 to fix CVE-2021-23337
`, out)
}

func TestRemediateAll(t *testing.T) {
	remediator := &remediatorMock{result: appliedResult}

	_, err := execute(remediator, "--all")

	assert.NoError(t, err)
	assert.Equal(t, remediation.Options{CVEs: []string{}, All: true}, remediator.options)
}

func TestRemediateJson(t *testing.T) {
	out, err := execute(&remediatorMock{result: appliedResult}, "--all", "--json")

	assert.NoError(t, err)
	assert.Contains(t, out, `"pullRequestId":42`)
	assert.Contains(t, out, `"updatedFiles":["package.json","package-lock.json"]`)
	assert.Contains(t, out, `"commitMessage":"chore: bump lodash to 4.17.21 to fix CVE-2021-23337"`)
}

func TestRemediateNothingToUpdate(t *testing.T) {
	out, err := execute(&remediatorMock{result: remediation.Result{PullRequestID: 7}}, "--all")

	assert.NoError(t, err)
	assert.Equal(t, "No files to update\nPR #7 created in backend\n", out)
}

func TestRemediateWithoutPullRequestID(t *testing.T) {
	result := appliedResult
	result.PullRequestID = 0

	out, err := execute(&remediatorMock{result: result}, "--all")

	assert.NoError(t, err)
	assert.NotContains(t, out, "PR #")
	assert.Contains(t, out, "Updated files:")
}

func TestRemediateCveAndAllAreExclusive(t *testing.T) {
	remediator := &remediatorMock{}

	_, err := execute(remediator, "--all", "--cve", "CVE-2021-1")

	assert.ErrorContains(t, err, "none of the others can be")
	assert.Equal(t, remediation.Options{}, remediator.options, "the remediator is not called")
}

func TestRemediateError(t *testing.T) {
	_, err := execute(&remediatorMock{err: remediation.ErrUncommitted}, "--all")

	var cmdErr cmderror.CommandError
	assert.ErrorAs(t, err, &cmdErr)
	assert.Equal(t, FailureExitCode, cmdErr.Code)
	assert.True(t, errors.Is(err, remediation.ErrUncommitted))
}

func TestRunEReportsThePullRequestOnFailure(t *testing.T) {
	failed := &remediatorMock{result: remediation.Result{PullRequestID: 42}, err: errors.New("the remediation response is invalid")}

	_, err := execute(failed, "--all")

	var cmdErr cmderror.CommandError
	assert.ErrorAs(t, err, &cmdErr)
	assert.Equal(t, FailureExitCode, cmdErr.Code)
	assert.ErrorContains(t, err, "the remediation response is invalid. PR #42 was already created in the backend")
}

func TestRunEFailureBeforeThePullRequest(t *testing.T) {
	_, err := execute(&remediatorMock{err: errors.New("no repository")}, "--all")

	assert.ErrorContains(t, err, "no repository")
	assert.NotContains(t, err.Error(), "PR #")
}
