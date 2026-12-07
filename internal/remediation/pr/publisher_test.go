package pr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/debricked/cli/internal/remediation"
	"github.com/debricked/cli/internal/remediation/scm"
	"github.com/debricked/cli/internal/remediation/scm/provider"
	"github.com/debricked/cli/internal/remediation/source"
	"github.com/stretchr/testify/assert"
)

// fakeGit records the git commands it is asked to run.
type fakeGit struct {
	branch   string
	head     string
	remote   string
	calls    []string
	failOn   string
	failWith error
	secrets  []string
	// cancel, if set, is called once the branch is pushed, as --timeout would.
	cancel context.CancelFunc
	// refs maps the refs that exist to whether HEAD is one of their ancestors.
	refs map[string]bool
}

func (g *fakeGit) record(call string) error {
	g.calls = append(g.calls, call)
	if g.failOn != "" && strings.HasPrefix(call, g.failOn) {
		return g.failWith
	}

	return nil
}

func (g *fakeGit) CurrentBranch(context.Context) (string, error) { return g.branch, nil }
func (g *fakeGit) Head(context.Context) (string, error)          { return g.head, nil }
func (g *fakeGit) RemoteURL(_ context.Context, remote string) (string, error) {
	return g.remote, g.record("remote " + remote)
}
func (g *fakeGit) HeadIsAncestorOf(_ context.Context, ref string) (bool, bool, error) {
	ancestor, found := g.refs[ref]

	return found, ancestor, nil
}
func (g *fakeGit) CreateBranch(_ context.Context, branch string) error {
	return g.record("branch " + branch)
}
func (g *fakeGit) Commit(_ context.Context, files []string, message string, _ string) error {
	return g.record("commit " + message + " " + strings.Join(files, ","))
}
func (g *fakeGit) Push(_ context.Context, remote string, branch string, header string) error {
	if g.cancel != nil {
		g.cancel()
	}

	return g.record("push " + remote + " " + branch + " " + header)
}
func (g *fakeGit) Checkout(ctx context.Context, ref string) error {
	if ctx.Err() != nil {
		return g.record("cancelled checkout " + ref)
	}

	return g.record("checkout " + ref)
}
func (g *fakeGit) Restore(ctx context.Context, files []string) error {
	if ctx.Err() != nil {
		return g.record("cancelled restore " + strings.Join(files, ","))
	}

	return g.record("restore " + strings.Join(files, ","))
}
func (g *fakeGit) DeleteBranch(_ context.Context, branch string) error {
	return g.record("delete " + branch)
}

// fakeRemediator fixes lodash for CVE-A and mime for CVE-B.
type fakeRemediator struct {
	calls []remediation.Options
	// writeErr fails writing the files of this vulnerability, or of every one if "*".
	writeErr string
}

var (
	lodash = remediation.Target{Recommendation: source.Recommendation{CVE: "CVE-2021-1", Package: "lodash"}, Manifests: []string{"package.json"}}
	mime   = remediation.Target{Recommendation: source.Recommendation{CVE: "CVE-2021-2", Package: "mime"}, Manifests: []string{"package.json"}}
)

func (f *fakeRemediator) Remediate(_ context.Context, options remediation.Options) (remediation.Result, error) {
	f.calls = append(f.calls, options)
	targets := []remediation.Target{lodash, mime}
	if len(options.Vulnerabilities) == 1 {
		for _, target := range targets {
			if target.Recommendation.CVE == options.Vulnerabilities[0] {
				targets = []remediation.Target{target}
			}
		}
	}
	result := remediation.Result{Status: remediation.StatusApplied, Commit: scannedCommit, Targets: targets}
	if options.DryRun {
		result.Status = remediation.StatusDryRun
	} else {
		result.Changes = []remediation.FileChange{{Path: "package-lock.json"}, {Path: "package.json"}}
		if f.writeErr == "*" || (len(options.Vulnerabilities) == 1 && options.Vulnerabilities[0] == f.writeErr) {
			result.Status = remediation.StatusDryRun

			return result, fmt.Errorf("%w. disk full", remediation.ErrWrite)
		}
	}

	return result, nil
}

func newTestPublisher(git *fakeGit, scmProvider *fakeProvider) (*Publisher, *fakeRemediator) {
	remediator := &fakeRemediator{}
	publisher := NewPublisher(remediator)
	publisher.newGit = func(_ string, secrets []string) scm.IGit {
		git.secrets = secrets

		return git
	}
	publisher.detect = func(config provider.Config) (provider.IProvider, error) {
		if config.RemoteURL == "" {
			return nil, errors.New("no remote")
		}

		return scmProvider, nil
	}

	return publisher, remediator
}

func TestPublishBulk(t *testing.T) {
	git := &fakeGit{branch: "main", remote: "https://github.com/org/web.git"}
	scmProvider := &fakeProvider{}
	publisher, _ := newTestPublisher(git, scmProvider)

	result, err := publisher.Publish(context.Background(), remediation.Options{}, Options{})

	assert.NoError(t, err)
	assert.Equal(t, []string{
		"remote origin",
		"branch debricked-fix-bulk_fix-1a2b3c4d5e6f7a8b",
		"commit Bulk fix vulnerabilities package-lock.json,package.json",
		"push origin debricked-fix-bulk_fix-1a2b3c4d5e6f7a8b Authorization: Basic fake",
		"checkout main",
	}, git.calls)
	assert.Equal(t, []remediation.PullRequest{{
		Identifier: "bulk_fix",
		Branch:     "debricked-fix-bulk_fix-1a2b3c4d5e6f7a8b",
		Base:       "main",
		Title:      BulkTitle,
		URL:        "https://scm/pr/101",
		Action:     remediation.PullRequestCreated,
		Closed:     []string{},
	}}, result.PullRequests)
	assert.Contains(t, scmProvider.created[0].Body, "| lodash |")
	assert.Contains(t, scmProvider.created[0].Body, "| mime |")
}

func TestPublishPerCve(t *testing.T) {
	git := &fakeGit{branch: "main", remote: "r"}
	scmProvider := &fakeProvider{}
	publisher, remediator := newTestPublisher(git, scmProvider)

	result, err := publisher.Publish(context.Background(), remediation.Options{Packages: []string{"lodash", "mime"}}, Options{Mode: ModePerCve, Base: "develop"})

	assert.NoError(t, err)
	assert.Equal(t, remediation.StatusApplied, result.Status)
	assert.Len(t, remediator.calls, 3)
	assert.True(t, remediator.calls[0].DryRun)
	assert.Equal(t, []string{"CVE-2021-1"}, remediator.calls[1].Vulnerabilities)
	assert.Equal(t, []string{"lodash", "mime"}, remediator.calls[1].Packages, "the user's filters are kept")
	assert.Equal(t, []string{"CVE-2021-2"}, remediator.calls[2].Vulnerabilities)

	assert.Len(t, result.PullRequests, 2)
	assert.Equal(t, "debricked-fix-CVE_2021_1-1a2b3c4d5e6f7a8b", result.PullRequests[0].Branch)
	assert.Equal(t, "Fix CVE–2021–1", result.PullRequests[0].Title)
	assert.Equal(t, "develop", result.PullRequests[0].Base)
	assert.Equal(t, "debricked-fix-CVE_2021_2-1a2b3c4d5e6f7a8b", result.PullRequests[1].Branch)
	assert.Equal(t, "develop", scmProvider.created[1].BaseRef)
	assert.Contains(t, scmProvider.created[0].Body, "| lodash |")
	assert.NotContains(t, scmProvider.created[0].Body, "| mime |")
	assert.Equal(t, 2, strings.Count(strings.Join(git.calls, "\n"), "checkout main"))
}

func TestPublishDryRunPlans(t *testing.T) {
	git := &fakeGit{branch: "main"}
	publisher, _ := newTestPublisher(git, &fakeProvider{})

	result, err := publisher.Publish(context.Background(), remediation.Options{DryRun: true}, Options{Mode: ModePerCve})

	assert.NoError(t, err)
	assert.Empty(t, git.calls, "a dry run runs no git command")
	assert.Equal(t, []remediation.PullRequest{
		{Identifier: "CVE_2021_1", Branch: "debricked-fix-CVE_2021_1-1a2b3c4d5e6f7a8b", Base: "main", Title: "Fix CVE–2021–1", Action: remediation.PullRequestPlanned},
		{Identifier: "CVE_2021_2", Branch: "debricked-fix-CVE_2021_2-1a2b3c4d5e6f7a8b", Base: "main", Title: "Fix CVE–2021–2", Action: remediation.PullRequestPlanned},
	}, result.PullRequests)
}

func TestPublishPushFailureCleansUp(t *testing.T) {
	git := &fakeGit{branch: "main", remote: "r", failOn: "push", failWith: errors.New("rejected")}
	scmProvider := &fakeProvider{prs: []provider.PR{openPR(1, "debricked-fix-bulk_fix-0000000000000000", "main", "", "")}}
	publisher, _ := newTestPublisher(git, scmProvider)

	result, err := publisher.Publish(context.Background(), remediation.Options{}, Options{})

	assert.NoError(t, err)
	assert.True(t, result.HasFailedPullRequest())
	assert.Equal(t, "rejected", result.PullRequests[0].Error)
	assert.Equal(t, []string{"checkout main", "delete debricked-fix-bulk_fix-1a2b3c4d5e6f7a8b"}, git.calls[len(git.calls)-2:])
	assert.Empty(t, scmProvider.closed, "nothing is closed when the push fails")
}

func TestPublishCommitFailureRestoresFiles(t *testing.T) {
	git := &fakeGit{branch: "main", remote: "r", failOn: "commit", failWith: errors.New("hook")}
	publisher, _ := newTestPublisher(git, &fakeProvider{})

	result, _ := publisher.Publish(context.Background(), remediation.Options{}, Options{})

	assert.True(t, result.HasFailedPullRequest())
	assert.Contains(t, git.calls, "restore package-lock.json,package.json")
	assert.Contains(t, git.calls, "checkout main")
}

func TestPublishDetachedHead(t *testing.T) {
	git := &fakeGit{head: "abc", remote: "r"}
	publisher, _ := newTestPublisher(git, &fakeProvider{})

	_, err := publisher.Publish(context.Background(), remediation.Options{}, Options{})
	assert.ErrorIs(t, err, ErrNoBaseBranch)

	result, err := publisher.Publish(context.Background(), remediation.Options{}, Options{Base: "main"})
	assert.NoError(t, err)
	assert.Equal(t, "main", result.PullRequests[0].Base)

	result, err = publisher.Publish(context.Background(), remediation.Options{}, Options{CIBranch: "release"})
	assert.NoError(t, err)
	assert.Equal(t, "release", result.PullRequests[0].Base)
	assert.Contains(t, git.calls, "checkout abc", "a detached HEAD is checked out again")
}

func TestPublishDryRunOnDetachedHeadNeedsNoBase(t *testing.T) {
	git := &fakeGit{head: "abc"}
	publisher, _ := newTestPublisher(git, &fakeProvider{})

	result, err := publisher.Publish(context.Background(), remediation.Options{DryRun: true}, Options{})

	assert.NoError(t, err)
	assert.Equal(t, remediation.PullRequestPlanned, result.PullRequests[0].Action)
	assert.Equal(t, "", result.PullRequests[0].Base)
}

func TestPublishRedactsTheDetectedToken(t *testing.T) {
	git := &fakeGit{branch: "main", remote: "r"}
	publisher, _ := newTestPublisher(git, &fakeProvider{})

	_, err := publisher.Publish(context.Background(), remediation.Options{}, Options{})

	assert.NoError(t, err)
	assert.Contains(t, git.secrets, "env-token")
}

func TestPublishCleansUpAfterTimeoutAndReportsSkipped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	git := &fakeGit{branch: "main", remote: "r", cancel: cancel}
	publisher, remediator := newTestPublisher(git, &fakeProvider{})

	result, err := publisher.Publish(ctx, remediation.Options{}, Options{Mode: ModePerCve})

	assert.NoError(t, err)
	assert.Contains(t, git.calls, "checkout main", "the original branch is checked out after the timeout")
	assert.Len(t, remediator.calls, 2, "the second vulnerability is not attempted")
	assert.Len(t, result.PullRequests, 2)
	assert.Equal(t, remediation.PullRequestFailed, result.PullRequests[1].Action)
	assert.Contains(t, result.PullRequests[1].Error, "not attempted")
	assert.True(t, result.HasFailedPullRequest())
}

func TestPublishPerCveStopsWhenTheBranchCannotBeRestored(t *testing.T) {
	git := &fakeGit{branch: "main", remote: "r", failOn: "checkout main", failWith: errors.New("locked")}
	publisher, remediator := newTestPublisher(git, &fakeProvider{})

	result, err := publisher.Publish(context.Background(), remediation.Options{}, Options{Mode: ModePerCve})

	assert.NoError(t, err)
	assert.Len(t, remediator.calls, 2, "the second fix would start from the first one's branch")
	assert.Len(t, result.PullRequests, 2)
	assert.Contains(t, result.PullRequests[0].Error, "Going back to main also failed: locked")
	assert.Contains(t, result.PullRequests[1].Error, "could not be restored after CVE_2021_1")
}

func TestPublishRefusesABaseBranchWithoutHead(t *testing.T) {
	git := &fakeGit{branch: "main", remote: "r", refs: map[string]bool{"refs/remotes/origin/develop": false, "refs/heads/develop": true}}
	publisher, remediator := newTestPublisher(git, &fakeProvider{})

	_, err := publisher.Publish(context.Background(), remediation.Options{}, Options{Base: "develop"})

	assert.ErrorIs(t, err, ErrBaseBranch)
	assert.ErrorContains(t, err, "commits that are only on main")
	assert.Empty(t, remediator.calls)
}

func TestPublishAcceptsABaseBranchAheadOfHead(t *testing.T) {
	git := &fakeGit{branch: "feature", remote: "r", refs: map[string]bool{"refs/heads/develop": true}}
	publisher, _ := newTestPublisher(git, &fakeProvider{})

	result, err := publisher.Publish(context.Background(), remediation.Options{}, Options{Base: "develop"})

	assert.NoError(t, err)
	assert.Equal(t, "develop", result.PullRequests[0].Base)
}

func TestPublishRestoresFilesAfterAWriteError(t *testing.T) {
	git := &fakeGit{branch: "main", remote: "r"}
	publisher, remediator := newTestPublisher(git, &fakeProvider{})
	remediator.writeErr = "*"

	_, err := publisher.Publish(context.Background(), remediation.Options{}, Options{})

	assert.ErrorIs(t, err, remediation.ErrWrite)
	assert.ErrorContains(t, err, "The files were restored")
	assert.Contains(t, git.calls, "restore package-lock.json,package.json")
}

func TestPublishPerCveRestoresFilesAfterAWriteErrorAndGoesOn(t *testing.T) {
	git := &fakeGit{branch: "main", remote: "r"}
	scmProvider := &fakeProvider{}
	publisher, remediator := newTestPublisher(git, scmProvider)
	remediator.writeErr = "CVE-2021-1"

	result, err := publisher.Publish(context.Background(), remediation.Options{}, Options{Mode: ModePerCve})

	assert.NoError(t, err)
	assert.Equal(t, "restore package-lock.json,package.json", git.calls[1])
	assert.Equal(t, remediation.PullRequestFailed, result.PullRequests[0].Action)
	assert.Equal(t, remediation.PullRequestCreated, result.PullRequests[1].Action)
	assert.Empty(t, result.WorkingTreeError)
}

func TestPublishBulkRecordsARestoreFailure(t *testing.T) {
	git := &fakeGit{branch: "main", remote: "r", failOn: "checkout main", failWith: errors.New("index.lock exists")}
	publisher, _ := newTestPublisher(git, &fakeProvider{})

	result, err := publisher.Publish(context.Background(), remediation.Options{}, Options{})

	assert.NoError(t, err)
	assert.Equal(t, "index.lock exists", result.WorkingTreeError)
}

func TestPublishFailsBeforeWritingWithoutProvider(t *testing.T) {
	git := &fakeGit{branch: "main"}
	publisher, remediator := newTestPublisher(git, &fakeProvider{})

	_, err := publisher.Publish(context.Background(), remediation.Options{}, Options{})

	assert.ErrorContains(t, err, "no remote")
	assert.Empty(t, remediator.calls)
}

func TestPublishMode(t *testing.T) {
	publisher, _ := newTestPublisher(&fakeGit{branch: "main"}, &fakeProvider{})

	_, err := publisher.Publish(context.Background(), remediation.Options{}, Options{Mode: "nope"})

	assert.ErrorIs(t, err, ErrMode)
}
