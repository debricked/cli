package remediation

import "github.com/debricked/cli/internal/remediation/source"

type Status string

const (
	// StatusNoRemediation means nothing in the repository could be fixed.
	StatusNoRemediation Status = "no_remediation"
	// StatusDryRun means the updated files were computed but not written.
	StatusDryRun Status = "dry_run"
	// StatusApplied means the updated files were written.
	StatusApplied Status = "applied"
	// StatusFailed means at least one manifest could not be updated, so nothing was written.
	StatusFailed Status = "failed"
)

type Stage string

const (
	StageUpdate   Stage = "update"
	StageValidate Stage = "validate"
)

// Target is a recommendation and the manifests it will be applied to.
type Target struct {
	Recommendation source.Recommendation `json:"recommendation"`
	// Manifests are paths relative to the repository root.
	Manifests []string `json:"manifests"`
}

// Skip is a recommendation that will not be applied, and why.
type Skip struct {
	Recommendation source.Recommendation `json:"recommendation"`
	Reason         string                `json:"reason"`
}

// FileChange is a file the remediation service changed.
type FileChange struct {
	Path     string `json:"path"`
	Manifest string `json:"manifest"`
	// Content is the updated content. It is only kept in memory, never printed.
	Content string `json:"-"`
}

// Failure is a manifest whose files could not be updated or did not pass validation.
type Failure struct {
	Manifest string `json:"manifest"`
	Path     string `json:"path,omitempty"`
	Stage    Stage  `json:"stage"`
	Reason   string `json:"reason"`
}

type PullRequestAction string

const (
	PullRequestCreated   PullRequestAction = "created"
	PullRequestUpdated   PullRequestAction = "updated"
	PullRequestUnchanged PullRequestAction = "unchanged"
	// PullRequestPlanned is a pull request that a dry run would open or update.
	PullRequestPlanned PullRequestAction = "planned"
	// PullRequestFailed is a pull request that could not be pushed, opened or updated.
	PullRequestFailed PullRequestAction = "failed"
)

// PullRequest is a pull request (or merge request) opened or updated for a fix.
type PullRequest struct {
	// Identifier is the fix's part of the branch name, e.g. CVE_2021_23337 or bulk_fix.
	Identifier string            `json:"identifier"`
	Branch     string            `json:"branch"`
	Base       string            `json:"base"`
	Title      string            `json:"title"`
	URL        string            `json:"url,omitempty"`
	Action     PullRequestAction `json:"action"`
	// Closed are the URLs of older pull requests for the same fix that this one replaced.
	Closed []string `json:"closed,omitempty"`
	Error  string   `json:"error,omitempty"`
}

type Result struct {
	Status       Status        `json:"status"`
	Repository   string        `json:"repository"`
	Commit       string        `json:"commit"`
	Targets      []Target      `json:"targets"`
	Skipped      []Skip        `json:"skipped"`
	Changes      []FileChange  `json:"changes"`
	Failed       []Failure     `json:"failed"`
	PullRequests []PullRequest `json:"pullRequests,omitempty"`
	// WorkingTreeError says why the original branch or files could not be restored after a pull
	// request was attempted.
	WorkingTreeError string `json:"workingTreeError,omitempty"`
}

// HasOpenedPullRequest is true if any pull request was opened, updated or already up to date.
func (r Result) HasOpenedPullRequest() bool {
	for _, pullRequest := range r.PullRequests {
		if pullRequest.Action != PullRequestFailed && pullRequest.Action != PullRequestPlanned {
			return true
		}
	}

	return false
}

// HasFailedPullRequest is true if any pull request could not be pushed, opened or updated.
func (r Result) HasFailedPullRequest() bool {
	for _, pullRequest := range r.PullRequests {
		if pullRequest.Action == PullRequestFailed {
			return true
		}
	}

	return false
}

// HasFailedValidation is true if any updated file failed validation.
func (r Result) HasFailedValidation() bool {
	for _, failure := range r.Failed {
		if failure.Stage == StageValidate {
			return true
		}
	}

	return false
}
