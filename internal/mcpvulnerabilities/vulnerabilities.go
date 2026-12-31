// Package mcpvulnerabilities implements the MCP server's vulnerability callbacks: it reads the
// local git repository, lists its latest scan through the Debricked agent API, and writes fixes
// with the remediator.
package mcpvulnerabilities

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/debricked/cli/internal/client"
	"github.com/debricked/cli/internal/git"
	"github.com/debricked/cli/internal/remediation"
	"github.com/debricked/fortify-sca-mcp/v26/pkg/server"
	goGit "github.com/go-git/go-git/v5"
)

const ListURI = "/api/1.0/open/agent/vulnerabilities/list"

// DefaultListTimeout bounds a list request, including retries.
const DefaultListTimeout = 2 * time.Minute

// maxListedFiles caps how many uncommitted files an error lists.
const maxListedFiles = 20

const maxResponseSize = 10 << 20

// maxCauseLength caps how much of an unclassified fix error is shown.
const maxCauseLength = 300

// Service implements server.Options.ListVulnerabilities and FixVulnerabilities.
type Service struct {
	DebClient  client.IDebClient
	Remediator remediation.IRemediator
	// ListTimeout defaults to DefaultListTimeout.
	ListTimeout time.Duration

	// mu serializes requests, as the Debricked client updates its token without locking.
	mu sync.Mutex
}

// listRequest is the agent API request body.
type listRequest struct {
	RepositoryName string   `json:"repositoryName,omitempty"`
	RepositoryURL  string   `json:"repositoryUrl,omitempty"`
	Branch         string   `json:"branch"`
	MinSeverity    string   `json:"minSeverity,omitempty"`
	CVEs           []string `json:"cves,omitempty"`
}

type apiError struct {
	ErrorCode string `json:"errorCode"`
	Message   string `json:"message"`
}

// localRepository is the git repository a request targets.
type localRepository struct {
	repo *goGit.Repository
	root string
	// branch is the checked out branch, or "" on a detached HEAD.
	branch string
	// head is the HEAD commit hash, or "" before the first commit.
	head string
}

func (s *Service) List(ctx context.Context, req server.ListVulnerabilitiesRequest) (*server.VulnerabilityList, error) {
	local, err := openRepository(req.Path)
	if err != nil {
		return nil, err
	}
	if req.RequireCleanWorkingTree {
		if err = checkClean(local.root); err != nil {
			return nil, err
		}
	}
	body, err := local.listRequest(req)
	if err != nil {
		return nil, err
	}
	list, err := s.fetchList(ctx, body)
	if err != nil {
		return nil, err
	}
	if list.Status == "vulnerabilities_listed" && body.Branch == local.branch && local.head != "" {
		list.LocalCommit = local.head
		list.IsStale = list.ScannedCommit != nil && !sameCommit(list.ScannedCommit.Hash, local.head)
	}

	return list, nil
}

func (s *Service) Fix(_ context.Context, req server.FixVulnerabilitiesRequest) (*server.FixVulnerabilitiesResult, error) {
	local, err := openRepository(req.Path)
	if err != nil {
		return nil, err
	}

	// The context is not used: once Debricked records the pull request, stopping early would lose
	// the files it computed.
	s.mu.Lock()
	result, err := s.Remediator.Remediate(remediation.Options{
		RootPath:   local.root,
		Repository: req.Repository,
		CVEs:       req.CVEs,
		All:        req.All,
		Branch:     req.Branch,
	})
	s.mu.Unlock()

	fixed := &server.FixVulnerabilitiesResult{
		Repository:    result.Repository,
		Branch:        result.Branch,
		UpdatedFiles:  result.UpdatedFiles,
		PullRequestID: result.PullRequestID,
		CommitMessage: result.CommitMessage,
		UndoCommand:   undoCommand(local, result.UpdatedFiles),
	}
	for _, notFixed := range result.NotFixed {
		fixed.NotFixed = append(fixed.NotFixed, server.NotFixedVulnerability{CVE: notFixed.CVE, Reason: notFixed.Reason})
	}
	if err != nil {
		return fixed, fixError(err, len(result.UpdatedFiles))
	}

	return fixed, nil
}

func openRepository(dir string) (*localRepository, error) {
	if dir == "" {
		dir = "."
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, vulnerabilityError(server.ErrorCodeNotAGitRepository, "The path is not a directory.")
	}
	if info, statErr := os.Stat(abs); statErr != nil || !info.IsDir() {
		return nil, vulnerabilityError(server.ErrorCodeNotAGitRepository, "The path is not a directory.")
	}
	repo, err := goGit.PlainOpenWithOptions(abs, &goGit.PlainOpenOptions{DetectDotGit: true, EnableDotGitCommonDir: true})
	if err != nil {
		return nil, vulnerabilityError(server.ErrorCodeNotAGitRepository, "The path is not inside a git repository.")
	}
	worktree, err := repo.Worktree()
	if err != nil {
		return nil, vulnerabilityError(server.ErrorCodeNotAGitRepository, "The git repository has no working tree.")
	}
	local := &localRepository{repo: repo, root: worktree.Filesystem.Root()}
	if head, headErr := repo.Head(); headErr == nil {
		local.head = head.Hash().String()
		if head.Name().IsBranch() {
			local.branch = head.Name().Short()
		}
	}

	return local, nil
}

func checkClean(root string) error {
	changed, err := remediation.ChangedFiles(root)
	if err != nil {
		if errors.Is(err, remediation.ErrNoGit) {
			return vulnerabilityError(server.ErrorCodeRemediationFailed, "git was not found. Install git: it is needed to check that the working tree is clean.")
		}

		return vulnerabilityError(server.ErrorCodeRemediationFailed, "Failed to read the git status.")
	}
	if len(changed) == 0 {
		return nil
	}
	sort.Strings(changed)
	message := fmt.Sprintf("The working tree has %d uncommitted changes.", len(changed))
	if len(changed) > maxListedFiles {
		changed = changed[:maxListedFiles]
	}

	return &server.VulnerabilityError{Code: server.ErrorCodeWorkingTreeDirty, Message: message, Files: changed}
}

func (local *localRepository) listRequest(req server.ListVulnerabilitiesRequest) (listRequest, error) {
	body := listRequest{Branch: req.Branch, MinSeverity: req.MinSeverity, CVEs: req.CVEs}
	if body.Branch == "" {
		if local.branch == "" {
			return listRequest{}, vulnerabilityError(server.ErrorCodeInvalidRequest, "HEAD is detached, so the branch is unknown. Pass branch.")
		}
		body.Branch = local.branch
	}
	if req.Repository != "" {
		body.RepositoryName = req.Repository

		return body, nil
	}
	remote, err := git.FindRemoteUrl(local.repo)
	if err != nil {
		return listRequest{}, vulnerabilityError(server.ErrorCodeInvalidRequest, "The git repository has no remote. Pass repository as the Debricked repository name.")
	}
	body.RepositoryURL = withoutCredentials(remote)
	if name, parseErr := git.ParseGitRemoteUrl(body.RepositoryURL); parseErr == nil {
		body.RepositoryName = name
	}

	return body, nil
}

// withoutCredentials removes the user and password of an HTTP(S) remote URL, which can hold a
// token. SSH user names are kept, as they are not secret.
func withoutCredentials(remote string) string {
	parsed, err := url.Parse(remote)
	if err != nil || parsed.User == nil {
		return remote
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
		parsed.User = nil
	default:
		parsed.User = url.User(parsed.User.Username())
	}

	return parsed.String()
}

func (s *Service) fetchList(ctx context.Context, body listRequest) (*server.VulnerabilityList, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	timeout := s.ListTimeout
	if timeout <= 0 {
		timeout = DefaultListTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type reply struct {
		status  int
		content []byte
		err     error
	}
	// The client cannot be cancelled, so the request runs on its own and is abandoned on timeout.
	done := make(chan reply, 1)
	go func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if ctx.Err() != nil {
			done <- reply{err: ctx.Err()}

			return
		}
		res, postErr := s.DebClient.Post(ListURI, "application/json", bytes.NewBuffer(encoded), 0)
		if postErr != nil {
			done <- reply{err: postErr}

			return
		}
		defer func() { _ = res.Body.Close() }()
		content, readErr := io.ReadAll(io.LimitReader(res.Body, maxResponseSize))
		done <- reply{status: res.StatusCode, content: content, err: readErr}
	}()

	select {
	case <-ctx.Done():
		return nil, vulnerabilityError(server.ErrorCodeTimeout, "Debricked did not answer in time.")
	case answer := <-done:
		if answer.err != nil {
			return nil, requestError(answer.err)
		}

		return parseList(answer.status, answer.content)
	}
}

func parseList(status int, content []byte) (*server.VulnerabilityList, error) {
	if status == http.StatusOK {
		var list server.VulnerabilityList
		if err := json.Unmarshal(content, &list); err != nil || (list.Status != "vulnerabilities_listed" && list.Status != "repository_suggestions") {
			return nil, vulnerabilityError(server.ErrorCodeVulnerabilitiesUnavailable, "Debricked returned an invalid response.")
		}
		if list.Vulnerabilities == nil {
			list.Vulnerabilities = []server.Vulnerability{}
		}

		return &list, nil
	}

	var failure apiError
	_ = json.Unmarshal(content, &failure)
	switch failure.ErrorCode {
	case server.ErrorCodeInvalidRequest, server.ErrorCodeRepositoryNotFound, server.ErrorCodeBranchNotFound, server.ErrorCodeRepositoryNotScanned:
		message := failure.Message
		if message == "" {
			message = "Debricked rejected the request."
		}

		return nil, vulnerabilityError(failure.ErrorCode, message)
	}
	switch status {
	case http.StatusUnauthorized:
		return nil, server.ErrAuthenticationRequired
	case http.StatusForbidden:
		return nil, vulnerabilityError(server.ErrorCodeAccessDenied, "Debricked denied access to the repository's vulnerabilities.")
	}

	return nil, vulnerabilityError(server.ErrorCodeVulnerabilitiesUnavailable, fmt.Sprintf("Debricked answered with status %d.", status))
}

// requestError maps an error from the Debricked client.
func requestError(err error) error {
	switch {
	case errors.Is(err, client.ErrUnauthorized):
		return fmt.Errorf("%w: %w", server.ErrAuthenticationRequired, err)
	case errors.Is(err, client.ErrForbidden):
		return vulnerabilityError(server.ErrorCodeAccessDenied, "Debricked denied access. Check that the account can view this repository.")
	case errors.Is(err, context.DeadlineExceeded):
		return vulnerabilityError(server.ErrorCodeTimeout, "Debricked did not answer in time.")
	}

	return vulnerabilityError(server.ErrorCodeVulnerabilitiesUnavailable, "Could not reach Debricked.")
}

func fixError(err error, written int) error {
	switch {
	case errors.Is(err, client.ErrUnauthorized):
		return fmt.Errorf("%w: %w", server.ErrAuthenticationRequired, err)
	case errors.Is(err, client.ErrForbidden):
		return vulnerabilityError(server.ErrorCodeAccessDenied, "Debricked denied access. Check that the account can fix this repository.")
	case errors.Is(err, remediation.ErrUncommitted):
		return vulnerabilityError(server.ErrorCodeWorkingTreeDirty, "The working tree has uncommitted changes.")
	case errors.Is(err, remediation.ErrNoGit):
		return vulnerabilityError(server.ErrorCodeRemediationFailed, "git was not found. Install git: it is needed to check that the working tree is clean.")
	case errors.Is(err, remediation.ErrInvalidResponse):
		return vulnerabilityError(server.ErrorCodeRemediationFailed, "Debricked returned fixes that cannot be written safely, so no files were written.")
	case errors.Is(err, remediation.ErrRequest):
		return vulnerabilityError(server.ErrorCodeRemediationFailed, "Debricked could not compute the fixes.")
	case written > 0:
		return vulnerabilityError(server.ErrorCodeRemediationFailed, "Writing the fixed files failed part way. Discard the updated files with the undo command.")
	}

	return vulnerabilityError(server.ErrorCodeRemediationFailed, "The fix failed: "+truncateMessage(err.Error(), maxCauseLength))
}

// truncateMessage cuts message to at most length runes.
func truncateMessage(message string, length int) string {
	if runes := []rune(message); len(runes) > length {
		return string(runes[:length]) + "…"
	}

	return message
}

// undoCommand discards the written files: tracked ones are checked out, new ones removed.
func undoCommand(local *localRepository, written []string) string {
	if len(written) == 0 {
		return ""
	}
	tracked := map[string]bool{}
	if index, err := local.repo.Storer.Index(); err == nil {
		for _, entry := range index.Entries {
			tracked[entry.Name] = true
		}
	}
	var restore, remove []string
	for _, file := range written {
		cleaned := path.Clean(filepath.ToSlash(file))
		if tracked[cleaned] {
			restore = append(restore, shellQuote(cleaned))
		} else {
			remove = append(remove, shellQuote(cleaned))
		}
	}
	gitCommand := "git -C " + shellQuote(local.root)
	var commands []string
	if len(restore) > 0 {
		commands = append(commands, gitCommand+" checkout -- "+strings.Join(restore, " "))
	}
	if len(remove) > 0 {
		commands = append(commands, gitCommand+" clean -f -- "+strings.Join(remove, " "))
	}

	return strings.Join(commands, " && ")
}

// shellQuote quotes a value for POSIX shells.
func shellQuote(value string) string {
	const safe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./@"
	if value != "" && strings.Trim(value, safe) == "" {
		return value
	}

	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// sameCommit compares hashes, allowing either to be abbreviated.
func sameCommit(a, b string) bool {
	a, b = strings.ToLower(strings.TrimSpace(a)), strings.ToLower(strings.TrimSpace(b))
	if len(a) < 7 || len(b) < 7 {
		return a == b
	}

	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

func vulnerabilityError(code, message string) error {
	return &server.VulnerabilityError{Code: code, Message: message}
}
