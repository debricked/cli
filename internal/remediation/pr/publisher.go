package pr

import (
	"context"
	"errors"
	"fmt"

	"github.com/debricked/cli/internal/remediation"
	"github.com/debricked/cli/internal/remediation/scm"
	"github.com/debricked/cli/internal/remediation/scm/provider"
)

const (
	// ModeBulk opens one pull request that fixes every vulnerability found.
	ModeBulk = "bulk"
	// ModePerCve opens one pull request per vulnerability.
	ModePerCve = "per-cve"
	// DefaultRemote is the git remote the branches are pushed to.
	DefaultRemote = "origin"
)

var (
	ErrNoBaseBranch = errors.New("could not tell which branch the pull request should target, as HEAD is detached. Set --base-branch")
	ErrMode         = errors.New("unsupported pull request mode")
	ErrBaseBranch   = errors.New("the checked out commit is not on the base branch")
)

type Options struct {
	// Mode is ModeBulk (the default) or ModePerCve.
	Mode string
	// Base is the branch the pull requests target. It defaults to the checked out branch, or to
	// CIBranch if HEAD is detached, as it often is in CI.
	Base     string
	CIBranch string
	// Remote defaults to DefaultRemote.
	Remote string
	// Author is the commit author, "Name <email>". It defaults to scm.DefaultAuthor.
	Author string
	// Provider says how to reach the SCM. RemoteURL is filled in from the git remote.
	Provider provider.Config
}

type IPublisher interface {
	// Publish remediates the repository and opens or updates a pull request for the fixes.
	Publish(ctx context.Context, remediationOptions remediation.Options, options Options) (remediation.Result, error)
}

type Publisher struct {
	remediator remediation.IRemediator
	newGit     func(dir string, secrets []string) scm.IGit
	detect     func(config provider.Config) (provider.IProvider, error)
}

func NewPublisher(remediator remediation.IRemediator) *Publisher {
	return &Publisher{
		remediator: remediator,
		newGit: func(dir string, secrets []string) scm.IGit {
			return scm.Git{Dir: dir, Secrets: secrets}
		},
		detect: provider.Detect,
	}
}

// session is one Publish call's repository state.
type session struct {
	git      scm.IGit
	scm      provider.IProvider
	base     string
	original string
	remote   string
	author   string
}

func (p *Publisher) Publish(ctx context.Context, remediationOptions remediation.Options, options Options) (remediation.Result, error) {
	mode := options.Mode
	if mode == "" {
		mode = ModeBulk
	}
	if mode != ModeBulk && mode != ModePerCve {
		return remediation.Result{}, fmt.Errorf("%w %q. Use %s or %s", ErrMode, mode, ModeBulk, ModePerCve)
	}

	dir := remediationOptions.RootPath
	if dir == "" {
		dir = "."
	}
	s := session{git: p.newGit(dir, []string{options.Provider.Token}), remote: options.Remote, author: options.Author}
	if s.remote == "" {
		s.remote = DefaultRemote
	}

	branch, err := s.git.CurrentBranch(ctx)
	if err != nil {
		return remediation.Result{}, err
	}
	s.original, s.base = branch, options.Base
	if s.original == "" {
		if s.original, err = s.git.Head(ctx); err != nil {
			return remediation.Result{}, err
		}
	}
	if s.base == "" {
		s.base = branch
	}
	if s.base == "" {
		s.base = options.CIBranch
	}
	if options.Base != "" && options.Base != branch {
		if err = s.checkBase(ctx); err != nil {
			return remediation.Result{}, err
		}
	}

	// A dry run pushes nothing, so it needs no base branch.
	if remediationOptions.DryRun {
		return p.plan(ctx, remediationOptions, mode, s.base)
	}
	if s.base == "" {
		return remediation.Result{}, ErrNoBaseBranch
	}

	// Fail before anything is written if the SCM cannot be reached.
	providerConfig := options.Provider
	if providerConfig.RemoteURL, err = s.git.RemoteURL(ctx, s.remote); err != nil {
		return remediation.Result{}, err
	}
	if s.scm, err = p.detect(providerConfig); err != nil {
		return remediation.Result{}, err
	}
	// The token may come from an environment variable, which the git errors must not show either.
	s.git = p.newGit(dir, []string{options.Provider.Token, s.scm.Token()})

	if mode == ModePerCve {
		return p.publishPerCve(ctx, remediationOptions, s)
	}

	result, err := p.remediator.Remediate(ctx, remediationOptions)
	if err != nil {
		err, _ = s.restoreAfterWriteError(ctx, result, err)

		return result, err
	}
	if result.Status != remediation.StatusApplied {
		return result, nil
	}
	meta := BulkMeta(result.Commit)
	pullRequest, restoreErr := s.publish(ctx, meta, Body(meta.Title, result.Targets, result.Changes), result.Changes)
	result.PullRequests = []remediation.PullRequest{pullRequest}
	if restoreErr != nil {
		result.WorkingTreeError = restoreErr.Error()
	}

	return result, nil
}

// checkBase makes sure the base branch holds the checked out commit, which the fix branch is built
// on. Otherwise the pull request would also carry the commits that are only on the checked out one.
func (s session) checkBase(ctx context.Context) error {
	// The remote branch is the one the pull request targets; the local one may be stale.
	for _, ref := range []string{"refs/remotes/" + s.remote + "/" + s.base, "refs/heads/" + s.base} {
		found, ancestor, err := s.git.HeadIsAncestorOf(ctx, ref)
		switch {
		case err != nil:
			return err
		case found && !ancestor:
			return fmt.Errorf(
				"%w %s, so the pull request would also carry the commits that are only on %s. Check out %s, or a branch based on it, first",
				ErrBaseBranch, s.base, s.original, s.base,
			)
		case found:
			return nil
		}
	}

	// The branch is not known locally, as in shallow CI clones, so the SCM is left to judge.
	return nil
}

// restoreAfterWriteError discards the files Remediate had written before it failed. They matched
// HEAD before, so nothing of the user's is lost. It returns the error to report, and the restore
// error if the files could not be restored.
func (s session) restoreAfterWriteError(ctx context.Context, result remediation.Result, err error) (error, error) {
	if !errors.Is(err, remediation.ErrWrite) || len(result.Changes) == 0 {
		return err, nil
	}
	files := make([]string, 0, len(result.Changes))
	for _, change := range result.Changes {
		files = append(files, change.Path)
	}
	if restoreErr := s.git.Restore(context.WithoutCancel(ctx), files); restoreErr != nil {
		return fmt.Errorf("%w. Restoring the files also failed: %w", err, restoreErr), restoreErr
	}

	return fmt.Errorf("%w. The files were restored", err), nil
}

// plan lists the pull requests that would be opened, without writing anything.
func (p *Publisher) plan(ctx context.Context, remediationOptions remediation.Options, mode string, base string) (remediation.Result, error) {
	result, err := p.remediator.Remediate(ctx, remediationOptions)
	if err != nil || result.Status != remediation.StatusDryRun {
		return result, err
	}

	metas := []Meta{BulkMeta(result.Commit)}
	if mode == ModePerCve {
		metas = []Meta{}
		for _, vulnerability := range vulnerabilitiesOf(result.Targets) {
			metas = append(metas, CveMeta(vulnerability, result.Commit))
		}
	}
	for _, meta := range metas {
		result.PullRequests = append(result.PullRequests, remediation.PullRequest{
			Identifier: meta.Identifier,
			Branch:     meta.Branch,
			Base:       base,
			Title:      meta.Title,
			Action:     remediation.PullRequestPlanned,
		})
	}

	return result, nil
}

// publishPerCve remediates and opens a pull request for each vulnerability in turn. One
// vulnerability failing does not stop the others, but a timeout or a working tree that could not be
// restored does: the vulnerabilities left are reported as failed.
func (p *Publisher) publishPerCve(ctx context.Context, remediationOptions remediation.Options, s session) (remediation.Result, error) {
	planOptions := remediationOptions
	planOptions.DryRun = true
	result, err := p.remediator.Remediate(ctx, planOptions)
	if err != nil || result.Status != remediation.StatusDryRun {
		return result, err
	}

	result.Status = remediation.StatusFailed
	result.Changes, result.Failed = []remediation.FileChange{}, []remediation.Failure{}
	var stop error
	for _, vulnerability := range vulnerabilitiesOf(result.Targets) {
		meta := CveMeta(vulnerability, result.Commit)
		if stop == nil && ctx.Err() != nil {
			stop = fmt.Errorf("not attempted, as the run was stopped. %w", ctx.Err())
		}
		if stop != nil {
			result.PullRequests = append(result.PullRequests, failed(meta, s.base, stop))

			continue
		}

		options := remediationOptions
		options.Vulnerabilities = []string{vulnerability}
		fixed, err := p.remediator.Remediate(ctx, options)
		switch {
		case err != nil:
			err, restoreErr := s.restoreAfterWriteError(ctx, fixed, err)
			result.PullRequests = append(result.PullRequests, failed(meta, s.base, err))
			if restoreErr != nil {
				result.WorkingTreeError = err.Error()
				stop = fmt.Errorf("not attempted, as the files written for %s could not be restored", meta.Identifier)
			}
		case fixed.Status != remediation.StatusApplied:
			result.Failed = append(result.Failed, fixed.Failed...)
			result.PullRequests = append(result.PullRequests, failed(meta, s.base, fmt.Errorf("the files were not updated (%s)", fixed.Status)))
		default:
			result.Status = remediation.StatusApplied
			result.Changes = append(result.Changes, fixed.Changes...)
			pullRequest, restoreErr := s.publish(ctx, meta, Body(meta.Title, fixed.Targets, fixed.Changes), fixed.Changes)
			result.PullRequests = append(result.PullRequests, pullRequest)
			// The next fix would start from this one's branch or files.
			if restoreErr != nil {
				result.WorkingTreeError = restoreErr.Error()
				stop = fmt.Errorf("not attempted, as the working tree could not be restored after %s. %w", meta.Identifier, restoreErr)
			}
		}
	}

	return result, nil
}

// publish commits the changed files to the fix branch, pushes it and opens or updates the pull
// request, then checks out the original branch again with its files unchanged. The error is set
// only if that could not be done.
func (s session) publish(ctx context.Context, meta Meta, body string, changes []remediation.FileChange) (remediation.PullRequest, error) {
	files := make([]string, 0, len(changes))
	for _, change := range changes {
		files = append(files, change.Path)
	}
	// Cleanup must run even after --timeout cancels ctx.
	cleanupCtx := context.WithoutCancel(ctx)
	fail := func(err error, restoreErr error) (remediation.PullRequest, error) {
		if restoreErr != nil {
			err = fmt.Errorf("%w. Going back to %s also failed: %w", err, s.original, restoreErr)
		}

		return failed(meta, s.base, err), restoreErr
	}

	if err := s.git.CreateBranch(ctx, meta.Branch); err != nil {
		return fail(err, s.git.Restore(cleanupCtx, files))
	}
	if err := s.git.Commit(ctx, files, meta.CommitMessage, s.author); err != nil {
		restoreErr := s.git.Restore(cleanupCtx, files)

		return fail(err, errors.Join(restoreErr, s.abandon(cleanupCtx, meta.Branch)))
	}
	if err := s.git.Push(ctx, s.remote, meta.Branch, s.scm.GitAuthHeader()); err != nil {
		return fail(err, s.abandon(cleanupCtx, meta.Branch))
	}
	if err := s.git.Checkout(cleanupCtx, s.original); err != nil {
		return fail(errors.New("the branch was pushed, but the pull request was not opened"), err)
	}

	outcome, err := Reconcile(ctx, s.scm, s.base, meta, body)
	pullRequest := remediation.PullRequest{
		Identifier: meta.Identifier,
		Branch:     meta.Branch,
		Base:       s.base,
		Title:      meta.Title,
		URL:        outcome.PR.URL,
		Action:     outcome.Action,
		Closed:     outcome.Closed,
	}
	if err != nil {
		pullRequest.Action, pullRequest.Error = remediation.PullRequestFailed, err.Error()
	}

	return pullRequest, nil
}

// abandon goes back to the original branch and deletes the fix branch.
func (s session) abandon(ctx context.Context, branch string) error {
	if err := s.git.Checkout(ctx, s.original); err != nil {
		return err
	}
	_ = s.git.DeleteBranch(ctx, branch)

	return nil
}

func failed(meta Meta, base string, err error) remediation.PullRequest {
	return remediation.PullRequest{
		Identifier: meta.Identifier,
		Branch:     meta.Branch,
		Base:       base,
		Title:      meta.Title,
		Action:     remediation.PullRequestFailed,
		Error:      err.Error(),
	}
}

// vulnerabilitiesOf lists each vulnerability of the targets once, by CVE ID if it has one.
func vulnerabilitiesOf(targets []remediation.Target) []string {
	seen := map[string]bool{}
	vulnerabilities := []string{}
	for _, target := range targets {
		vulnerability := target.Recommendation.CVE
		if vulnerability == "" {
			vulnerability = target.Recommendation.VulnerabilityID
		}
		if vulnerability != "" && !seen[vulnerability] {
			seen[vulnerability] = true
			vulnerabilities = append(vulnerabilities, vulnerability)
		}
	}

	return vulnerabilities
}
