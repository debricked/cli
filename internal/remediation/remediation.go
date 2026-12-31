// Package remediation gets the fixes Debricked computes for a repository's vulnerabilities and
// writes them to the local files. The user reviews the changes, then commits and pushes them.
package remediation

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/debricked/cli/internal/client"
	"github.com/debricked/cli/internal/git"
	goGit "github.com/go-git/go-git/v5"
)

const RemediateUri = "/api/1.0/cli/v1/remediate"

const maxErrorBodyLength = 300

// maxListedChanges caps how many changed files an error lists.
const maxListedChanges = 10

var (
	ErrRequest         = errors.New("the remediation request failed")
	ErrInvalidResponse = errors.New("the remediation response is invalid")
	ErrUncommitted     = errors.New("the repository has uncommitted changes")
	ErrNoGit           = errors.New("git was not found")
	ErrNoTarget        = errors.New("set the CVEs to fix with --cve, or fix every vulnerability with --all")
	ErrBothTargets     = errors.New("--all fixes every vulnerability, so it cannot be combined with --cve")
)

type Options struct {
	// RootPath is the repository root. It defaults to the working directory.
	RootPath string
	// Repository is "owner/name". It defaults to the name read from the git remote.
	Repository string
	CVEs       []string
	// All fixes every known vulnerability instead of CVEs.
	All bool
	// Branch is the branch the fixes are computed from. It defaults to the checked out branch, as
	// the files are written to it; on a detached HEAD the backend uses the default branch.
	Branch string
}

// File is the new contents of a file.
type File struct {
	Path     string `json:"path"`
	Contents string `json:"contents"`
}

// request is the remediation request. The owner is the authenticated user's company.
type request struct {
	// Repo is the Debricked repository name, "owner/name".
	Repo       string `json:"repo"`
	CVEs       string `json:"cves,omitempty"`
	ResolveAll bool   `json:"resolveAll"`
	BranchName string `json:"branchName,omitempty"`
}

type response struct {
	Success            bool       `json:"success"`
	RecommendedVersion string     `json:"recommendedVersion"`
	UpdatedFiles       []File     `json:"updatedFiles"`
	CommitMessage      string     `json:"commitMessage"`
	PullRequestID      int        `json:"pullRequestId"`
	Error              string     `json:"error"`
	Errors             []string   `json:"errors"`
	NotFixed           []NotFixed `json:"notFixed"`
}

// NotFixed is a requested vulnerability the backend could not fix, and why.
type NotFixed struct {
	CVE    string `json:"cve"`
	Reason string `json:"reason"`
}

type Result struct {
	Repository         string `json:"repository"`
	Branch             string `json:"branch,omitempty"`
	PullRequestID      int    `json:"pullRequestId"`
	RecommendedVersion string `json:"recommendedVersion"`
	// CommitMessage is the commit message the backend suggests for the changes.
	CommitMessage string `json:"commitMessage"`
	// UpdatedFiles are the paths written, relative to the repository root.
	UpdatedFiles []string `json:"updatedFiles"`
	// NotFixed lists the vulnerabilities the backend reported it could not fix.
	NotFixed []NotFixed `json:"notFixed,omitempty"`
}

type IRemediator interface {
	Remediate(options Options) (Result, error)
}

type Remediator struct {
	DebClient client.IDebClient
}

func (r Remediator) Remediate(options Options) (Result, error) {
	cves, err := targetCVEs(options)
	if err != nil {
		return Result{}, err
	}

	rootPath := options.RootPath
	if rootPath == "" {
		rootPath = "."
	}
	target, err := cleanRepository(rootPath, options)
	if err != nil {
		return Result{}, err
	}

	reply, err := r.fetch(request{
		Repo:       target.repository,
		CVEs:       strings.Join(cves, ","),
		ResolveAll: options.All,
		BranchName: target.branch,
	})
	if err != nil {
		return Result{}, err
	}
	result := Result{
		Repository:         target.repository,
		Branch:             target.branch,
		PullRequestID:      reply.PullRequestID,
		RecommendedVersion: reply.RecommendedVersion,
		CommitMessage:      reply.CommitMessage,
		UpdatedFiles:       []string{},
		NotFixed:           reply.NotFixed,
	}
	if err = checkPaths(reply.UpdatedFiles); err != nil {
		return result, err
	}
	result.UpdatedFiles, err = write(rootPath, reply.UpdatedFiles)

	return result, err
}

func targetCVEs(options Options) ([]string, error) {
	cves := []string{}
	for _, cve := range options.CVEs {
		if cve = strings.TrimSpace(cve); cve != "" {
			cves = append(cves, cve)
		}
	}
	switch {
	case options.All && len(cves) > 0:
		return nil, ErrBothTargets
	case !options.All && len(cves) == 0:
		return nil, ErrNoTarget
	}

	return cves, nil
}

// target is the repository and branch the fixes are computed for.
type target struct {
	// repository is "owner/name".
	repository string
	// branch is empty on a detached HEAD.
	branch string
}

// cleanRepository returns the repository at rootPath and its branch, once its working tree is
// known to be clean.
func cleanRepository(rootPath string, options Options) (target, error) {
	repo, err := git.FindRepository(rootPath)
	if err != nil {
		return target{}, fmt.Errorf("no git repository at %s. Run the command from the repository root. %w", rootPath, err)
	}
	// Checked before the request, as the backend records a pull request for every one.
	changed, err := ChangedFiles(rootPath)
	if err != nil {
		return target{}, err
	}
	if err = checkClean(changed); err != nil {
		return target{}, err
	}
	repository := options.Repository
	if repository == "" {
		if repository, err = git.FindRepositoryName(repo, rootPath); err != nil {
			return target{}, fmt.Errorf("failed to find the repository name. Set it with --repository. %w", err)
		}
	}
	slash := strings.LastIndex(repository, "/")
	if slash <= 0 || slash == len(repository)-1 {
		return target{}, fmt.Errorf("invalid repository %q. Use the form owner/name", repository)
	}
	branch := strings.TrimSpace(options.Branch)
	if branch == "" {
		branch = checkedOutBranch(repo)
	}

	return target{repository: repository, branch: branch}, nil
}

// checkedOutBranch returns the name of the checked out branch, or "" on a detached HEAD.
func checkedOutBranch(repo *goGit.Repository) string {
	head, err := repo.Head()
	if err != nil || !head.Name().IsBranch() {
		return ""
	}

	return head.Name().Short()
}

func (r Remediator) fetch(body request) (response, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return response{}, err
	}
	res, err := r.DebClient.PostOnce(RemediateUri, "application/json", bytes.NewBuffer(encoded))
	if err != nil {
		return response{}, fmt.Errorf("%w. %w", ErrRequest, err)
	}
	defer func() { _ = res.Body.Close() }()
	content, err := io.ReadAll(res.Body)
	if err != nil {
		return response{}, fmt.Errorf("%w. %w", ErrRequest, err)
	}

	return parseResponse(res.StatusCode, content)
}

func parseResponse(statusCode int, content []byte) (response, error) {
	var reply response
	parseErr := json.Unmarshal(content, &reply)
	succeeded := statusCode == http.StatusOK || statusCode == http.StatusCreated
	switch {
	case succeeded && parseErr != nil:
		return response{}, fmt.Errorf("%w. %w", ErrInvalidResponse, parseErr)
	case succeeded && reply.Success:
		return reply, nil
	case parseErr == nil && reply.Error != "":
		return response{}, fmt.Errorf("%w. %s", ErrRequest, reply.Error)
	case parseErr == nil && len(reply.Errors) > 0:
		return response{}, fmt.Errorf("%w. %s", ErrRequest, strings.Join(reply.Errors, ". "))
	}

	return response{}, fmt.Errorf("%w. Status code %d. %s", ErrRequest, statusCode, truncate(string(content), maxErrorBodyLength))
}

// checkPaths rejects paths outside the repository, inside a .git directory at any depth, that
// cannot name a file, or that are listed twice, so that a response can never write anywhere else.
// Names are compared case-insensitively, as macOS and Windows file systems ignore case.
func checkPaths(files []File) error {
	seen := map[string]bool{}
	for _, file := range files {
		if !isSafePath(file.Path) {
			return fmt.Errorf("%w. Unsafe file path %q", ErrInvalidResponse, file.Path)
		}
		key := strings.ToLower(filepath.ToSlash(filepath.Clean(filepath.FromSlash(file.Path))))
		if seen[key] {
			return fmt.Errorf("%w. File %q is listed twice", ErrInvalidResponse, file.Path)
		}
		seen[key] = true
	}

	return nil
}

func isSafePath(path string) bool {
	local := filepath.FromSlash(path)
	cleaned := filepath.Clean(local)
	if !filepath.IsLocal(local) || cleaned == "." || strings.HasSuffix(filepath.ToSlash(path), "/") {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(cleaned), "/") {
		if isGitDir(part) {
			return false
		}
	}

	return true
}

// isGitDir is true for names that resolve to a .git directory on some file system: any case, an
// NTFS stream suffix (".git::$INDEX_ALLOCATION"), trailing dots or spaces, which Windows drops, and
// the Windows short name GIT~1.
func isGitDir(name string) bool {
	name, _, _ = strings.Cut(name, ":")
	name = strings.TrimRight(name, ". ")

	return strings.EqualFold(name, ".git") || strings.HasPrefix(strings.ToUpper(name), "GIT~")
}

// ChangedFiles lists what git status reports at rootPath: staged, unstaged and untracked files,
// not ignored ones. The git binary is required, as go-git's status differs from it for line
// endings, global ignore files and submodules.
func ChangedFiles(rootPath string) ([]string, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, fmt.Errorf("%w. Install git: it is needed to check that the working tree is clean", ErrNoGit)
	}
	command := exec.Command("git", "status", "--porcelain=v1", "-z")
	command.Dir = rootPath
	command.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	output, err := command.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			err = fmt.Errorf("%w. %s", err, strings.TrimSpace(string(exitErr.Stderr)))
		}

		return nil, fmt.Errorf("failed to read the git status. %w", err)
	}

	changed := []string{}
	entries := strings.Split(string(output), "\x00")
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < 4 {
			continue
		}
		changed = append(changed, entry[3:])
		// A rename or copy, in the index or the working tree, is followed by its original path.
		if strings.ContainsAny(entry[:2], "RC") {
			i++
		}
	}

	return changed, nil
}

func checkClean(changed []string) error {
	if len(changed) == 0 {
		return nil
	}

	sort.Strings(changed)
	listed := strings.Join(changed, ", ")
	if len(changed) > maxListedChanges {
		listed = fmt.Sprintf("%s and %d more", strings.Join(changed[:maxListedChanges], ", "), len(changed)-maxListedChanges)
	}

	return fmt.Errorf("%w: %s. Commit, stash or remove them, then run the command again", ErrUncommitted, listed)
}

// write writes the files through an os.Root, which also refuses symlinks leading out of rootPath.
// Every target is checked first, so that a path that cannot be written fails before any file is.
func write(rootPath string, files []File) ([]string, error) {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	if err = checkTargets(root, files); err != nil {
		return []string{}, err
	}

	written := []string{}
	for _, file := range files {
		local := filepath.FromSlash(file.Path)
		mode := os.FileMode(0644)
		if info, err := root.Stat(local); err == nil {
			mode = info.Mode().Perm()
		}
		if dir := filepath.Dir(local); dir != "." {
			if err = root.MkdirAll(dir, 0755); err != nil {
				return written, writeError(file.Path, written, err)
			}
		}
		if err = root.WriteFile(local, []byte(file.Contents), mode); err != nil {
			return written, writeError(file.Path, written, err)
		}
		written = append(written, file.Path)
	}

	return written, nil
}

// checkTargets fails if a file would replace a directory, or if one of its parent directories
// is an existing file.
func checkTargets(root *os.Root, files []File) error {
	for _, file := range files {
		local := filepath.Clean(filepath.FromSlash(file.Path))
		if info, err := root.Lstat(local); err == nil && info.IsDir() {
			return fmt.Errorf("%w. %q is a directory", ErrInvalidResponse, file.Path)
		}
		for dir := filepath.Dir(local); dir != "."; dir = filepath.Dir(dir) {
			if info, err := root.Lstat(dir); err == nil && !info.IsDir() {
				return fmt.Errorf("%w. %q is not a directory, so %q cannot be written", ErrInvalidResponse, filepath.ToSlash(dir), file.Path)
			}
		}
	}

	return nil
}

func writeError(path string, written []string, err error) error {
	return fmt.Errorf("failed to write %s. %w. Already written: [%s]. Discard them with git checkout", path, err, strings.Join(written, ", "))
}

func truncate(value string, length int) string {
	if len(value) <= length {
		return value
	}

	return value[:length] + "…"
}
