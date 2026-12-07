package pr

import (
	"context"
	"fmt"
	"strings"

	"github.com/debricked/cli/internal/remediation"
	"github.com/debricked/cli/internal/remediation/scm/provider"
)

// Outcome is what Reconcile did.
type Outcome struct {
	PR     provider.PR
	Action remediation.PullRequestAction
	// Closed are the URLs of the pull requests that were replaced.
	Closed []string
}

// Reconcile opens the pull request for meta.Branch into base, or updates the one that is already
// open. It follows the rules the Debricked service uses (ScmApi::createOrUpdatePullRequest):
//   - an open pull request from the same branch is updated if its title or body differ;
//   - an open pull request for the same fix (same branch prefix) from another branch, i.e. based on
//     an older commit, is closed, as the new one replaces it;
//   - pull requests with another prefix fix something else and are left alone.
//
// Replaced pull requests are closed only once the new one is open, so that a failure never leaves
// the fix without an open pull request. The branch must already be pushed.
func Reconcile(ctx context.Context, scm provider.IProvider, base string, meta Meta, body string) (Outcome, error) {
	// Compare against the body as stored, or a shortened body would be updated on every run.
	if limiter, ok := scm.(provider.IBodyLimiter); ok {
		body = limiter.FitBody(body)
	}

	open, err := scm.ListOpen(ctx, base)
	if err != nil {
		return Outcome{}, err
	}

	outcome := Outcome{Closed: []string{}}
	var existing *provider.PR
	replaced := []provider.PR{}
	for i := range open {
		pullRequest := open[i]
		if pullRequest.BaseRef != base || !strings.HasPrefix(pullRequest.HeadRef, meta.BranchPrefix) {
			continue
		}
		if pullRequest.HeadRef == meta.Branch {
			if existing == nil && (pullRequest.State == "" || pullRequest.State == "open") {
				existing = &pullRequest
			}

			continue
		}
		replaced = append(replaced, pullRequest)
	}

	if existing == nil {
		created, err := scm.Create(ctx, meta.Branch, base, meta.Title, body)
		if err != nil {
			return outcome, err
		}
		outcome.PR, outcome.Action = created, remediation.PullRequestCreated
	} else {
		outcome.PR, outcome.Action = *existing, remediation.PullRequestUnchanged
		if existing.Title != meta.Title || existing.Body != body {
			if err = scm.Update(ctx, existing.Number, meta.Title, body); err != nil {
				return outcome, err
			}
			outcome.PR.Title, outcome.PR.Body, outcome.Action = meta.Title, body, remediation.PullRequestUpdated
		}
	}

	for _, pullRequest := range replaced {
		if err = scm.Close(ctx, pullRequest.Number); err != nil {
			return outcome, fmt.Errorf("failed to close the replaced pull request %s. %w", pullRequest.URL, err)
		}
		outcome.Closed = append(outcome.Closed, pullRequest.URL)
	}

	return outcome, nil
}
