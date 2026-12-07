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
	"github.com/debricked/cli/internal/remediation/pr"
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

type publisherMock struct {
	result  remediation.Result
	err     error
	called  bool
	options remediation.Options
	publish pr.Options
}

func (m *publisherMock) Publish(_ context.Context, options remediation.Options, publish pr.Options) (remediation.Result, error) {
	m.called, m.options, m.publish = true, options, publish

	return m.result, m.err
}

func execute(mock *remediatorMock, args ...string) (string, string, error) {
	return executeWith(mock, &publisherMock{}, args...)
}

func executeWith(mock *remediatorMock, publisher *publisherMock, args ...string) (string, string, error) {
	viper.Reset()
	cmd := NewRemediateCmd(mock, publisher)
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
	cmd := NewRemediateCmd(&remediatorMock{}, &publisherMock{})

	for _, flag := range []string{
		RepositoryFlag, CommitFlag, VulnerabilityFlag, PackageFlag, ExclusionFlag, InclusionFlag, DryRunFlag, JsonFlag, TimeoutFlag,
		CreatePrFlag, PrModeFlag, BaseBranchFlag, ScmProviderFlag, ScmApiUrlFlag, ScmTokenFlag, CommitAuthorFlag,
	} {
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

var publishedResult = remediation.Result{
	Status:  remediation.StatusApplied,
	Targets: plannedResult.Targets,
	Changes: []remediation.FileChange{{Path: "package.json"}},
	PullRequests: []remediation.PullRequest{{
		Identifier: "bulk_fix",
		Branch:     "debricked-fix-bulk_fix-1a2b3c4d5e6f7a8b",
		Base:       "main",
		Title:      pr.BulkTitle,
		URL:        "https://github.com/org/web/pull/7",
		Action:     remediation.PullRequestCreated,
		Closed:     []string{"https://github.com/org/web/pull/3"},
	}},
}

func TestRunECreatePrUsesPublisher(t *testing.T) {
	t.Setenv("DEBRICKED_SCM_TOKEN", "env-scm-token")
	for _, key := range []string{"CI_COMMIT_BRANCH", "BITBUCKET_BRANCH", "BITBUCKET_PR_ID", "BUILD_SOURCEBRANCH"} {
		t.Setenv(key, "")
	}
	t.Setenv("GITHUB_REF", "refs/heads/ci-branch")
	remediator := &remediatorMock{}
	publisher := &publisherMock{result: publishedResult}

	out, errOut, err := executeWith(remediator, publisher, "repo", "--create-pr", "--pr-mode", "per-cve", "--base-branch", "develop",
		"--scm-provider", "gitlab", "--scm-api-url", "https://git.example/api/v4", "--commit-author", "Bot <bot@example.com>", "-r", "org/web")

	assert.NoError(t, err)
	assert.True(t, publisher.called)
	assert.Equal(t, remediation.Options{}, remediator.options, "the remediator is not called directly")
	assert.Equal(t, "repo", publisher.options.RootPath)
	assert.Equal(t, "per-cve", publisher.publish.Mode)
	assert.Equal(t, "develop", publisher.publish.Base)
	assert.Equal(t, "ci-branch", publisher.publish.CIBranch)
	assert.Equal(t, "Bot <bot@example.com>", publisher.publish.Author)
	assert.Equal(t, "gitlab", publisher.publish.Provider.Provider)
	assert.Equal(t, "https://git.example/api/v4", publisher.publish.Provider.APIURL)
	assert.Equal(t, "env-scm-token", publisher.publish.Provider.Token)
	assert.Equal(t, "org/web", publisher.publish.Provider.Repository)
	assert.Contains(t, out, "Pull requests:\n  created https://github.com/org/web/pull/7 (debricked-fix-bulk_fix-1a2b3c4d5e6f7a8b -> main)\n    replaced https://github.com/org/web/pull/3\n")
	assert.Contains(t, errOut, "The fixes were committed to the fix branch")
	assert.NotContains(t, out+errOut, "env-scm-token")
}

func TestRunEDefaultsToBulk(t *testing.T) {
	publisher := &publisherMock{result: publishedResult}

	_, _, err := executeWith(&remediatorMock{}, publisher, "--create-pr")

	assert.NoError(t, err)
	assert.Equal(t, pr.ModeBulk, publisher.publish.Mode)
	assert.Equal(t, "auto", publisher.publish.Provider.Provider)
}

func TestRunEWithoutCreatePrDoesNotPublish(t *testing.T) {
	publisher := &publisherMock{}

	_, _, err := executeWith(&remediatorMock{result: plannedResult}, publisher, "--dry-run")

	assert.NoError(t, err)
	assert.False(t, publisher.called)
}

func TestRunEPrintsPlannedPullRequests(t *testing.T) {
	result := plannedResult
	result.PullRequests = []remediation.PullRequest{{Branch: "debricked-fix-bulk_fix-abc", Base: "main", Title: pr.BulkTitle, Action: remediation.PullRequestPlanned}}

	out, errOut, err := executeWith(&remediatorMock{}, &publisherMock{result: result}, "--create-pr", "--dry-run")

	assert.NoError(t, err)
	assert.Contains(t, out, "  would open debricked-fix-bulk_fix-abc -> main: Bulk vulnerability fix - Lockfile fix\n")
	assert.Contains(t, errOut, "Dry run: no files were written")
}

func TestRunEPullRequestFailedExitCode(t *testing.T) {
	result := publishedResult
	result.PullRequests = []remediation.PullRequest{{Branch: "b", Base: "main", Action: remediation.PullRequestFailed, Error: "push rejected"}}

	out, errOut, err := executeWith(&remediatorMock{}, &publisherMock{result: result}, "--create-pr")

	var cmdErr cmderror.CommandError
	assert.ErrorAs(t, err, &cmdErr)
	assert.Equal(t, PullRequestFailedExitCode, cmdErr.Code)
	assert.Contains(t, out, "  failed b -> main\n")
	assert.Contains(t, errOut, "Pull request b failed: push rejected")
	assert.Contains(t, errOut, "Not every pull request could be opened. The working tree is unchanged")
	assert.NotContains(t, errOut, "committed to the fix branch")
}

func TestRunEPerCvePartialValidationFailureExitCode(t *testing.T) {
	result := publishedResult
	result.Failed = []remediation.Failure{{Manifest: "package.json", Stage: remediation.StageValidate, Reason: "bad"}}
	result.PullRequests = []remediation.PullRequest{
		{Branch: "a", Base: "main", URL: "u", Action: remediation.PullRequestCreated},
		{Branch: "b", Base: "main", Action: remediation.PullRequestFailed, Error: "the files were not updated (failed)"},
	}

	_, _, err := executeWith(&remediatorMock{}, &publisherMock{result: result}, "--create-pr", "--pr-mode", "per-cve")

	var cmdErr cmderror.CommandError
	assert.ErrorAs(t, err, &cmdErr)
	assert.Equal(t, PullRequestFailedExitCode, cmdErr.Code)
	assert.NotContains(t, err.Error(), "nothing was written")
}

func TestRunEPrintsWorkingTreeError(t *testing.T) {
	result := publishedResult
	result.PullRequests = []remediation.PullRequest{{Branch: "b", Base: "main", Action: remediation.PullRequestFailed, Error: "push rejected"}}
	result.WorkingTreeError = "index.lock exists"

	_, errOut, _ := executeWith(&remediatorMock{}, &publisherMock{result: result}, "--create-pr")

	assert.Contains(t, errOut, "The working tree could not be restored: index.lock exists")
	assert.NotContains(t, errOut, "The working tree is unchanged")
}

func TestRunEPublishError(t *testing.T) {
	_, _, err := executeWith(&remediatorMock{}, &publisherMock{err: errors.New("no SCM token found")}, "--create-pr")

	var cmdErr cmderror.CommandError
	assert.ErrorAs(t, err, &cmdErr)
	assert.Equal(t, FailureExitCode, cmdErr.Code)
}

func TestCiBranch(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}

	assert.Equal(t, "main", ciBranch(env(map[string]string{"CI_COMMIT_BRANCH": "main"})))
	assert.Equal(t, "dev", ciBranch(env(map[string]string{"GITHUB_REF": "refs/heads/dev", "GITHUB_REF_NAME": "dev"})))
	assert.Equal(t, "", ciBranch(env(map[string]string{"GITHUB_REF": "refs/pull/42/merge", "GITHUB_REF_TYPE": "branch", "GITHUB_REF_NAME": "42/merge"})))
	assert.Equal(t, "", ciBranch(env(map[string]string{"GITHUB_REF": "refs/tags/v1", "GITHUB_REF_TYPE": "tag", "GITHUB_REF_NAME": "v1"})))
	assert.Equal(t, "feature/x", ciBranch(env(map[string]string{"BITBUCKET_BRANCH": "feature/x"})))
	assert.Equal(t, "", ciBranch(env(map[string]string{"BITBUCKET_BRANCH": "feature/x", "BITBUCKET_PR_ID": "12"})))
	assert.Equal(t, "release/1", ciBranch(env(map[string]string{"BUILD_SOURCEBRANCH": "refs/heads/release/1"})))
	assert.Equal(t, "", ciBranch(env(map[string]string{"BUILD_SOURCEBRANCH": "refs/pull/7/merge"})))
	assert.Equal(t, "", ciBranch(env(nil)))
}
