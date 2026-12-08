// Package remediation fetches the fixes Debricked computed for a fix scan and writes them to the
// local files. The user reviews the changes, then commits them and opens the pull request.
package remediation

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/debricked/cli/internal/client"
	"github.com/debricked/cli/internal/git"
	goGit "github.com/go-git/go-git/v5"
)

// RemediateUri is provisional until the backend's contract is final.
const RemediateUri = "/api/1.0/open/remediate"

const (
	modeCreateDirectly = "create_directly"
	maxErrorBodyLength = 300
)

var (
	ErrRequest         = errors.New("the remediation request failed")
	ErrInvalidResponse = errors.New("the remediation response is invalid")
	ErrUncommitted     = errors.New("files to update have uncommitted changes")
	ErrNoRequestID     = errors.New("a request ID is required")
)

type Options struct {
	// RootPath is the repository root. It defaults to the working directory.
	RootPath string
	// Repository defaults to the name read from the git remote.
	Repository string
	RequestID  string
	// CVEs, if set, limit the fixes to these vulnerabilities.
	CVEs []string
}

// Fix is one vulnerability fix and the files it changes.
type Fix struct {
	CVE            string   `json:"cve"`
	Package        string   `json:"package"`
	CurrentVersion string   `json:"currentVersion"`
	FixedVersion   string   `json:"fixedVersion"`
	Files          []string `json:"files"`
}

// File is the updated content of a file, with every fix applied.
type File struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type response struct {
	RequestID     string `json:"requestId"`
	PullRequestID int    `json:"pullRequestId"`
	Status        string `json:"status"`
	Fixes         []Fix  `json:"fixes"`
	Files         []File `json:"files"`
}

type Result struct {
	Repository    string `json:"repository"`
	RequestID     string `json:"requestId"`
	PullRequestID int    `json:"pullRequestId"`
	Status        string `json:"status"`
	Fixes         []Fix  `json:"fixes"`
	// UpdatedFiles are the paths written, relative to the repository root.
	UpdatedFiles []string `json:"updatedFiles"`
}

type IRemediator interface {
	Remediate(options Options) (Result, error)
}

type Remediator struct {
	DebClient client.IDebClient
}

func (r Remediator) Remediate(options Options) (Result, error) {
	if options.RequestID == "" {
		return Result{}, ErrNoRequestID
	}
	rootPath := options.RootPath
	if rootPath == "" {
		rootPath = "."
	}
	repo, err := git.FindRepository(rootPath)
	if err != nil {
		return Result{}, fmt.Errorf("no git repository at %s. Run the command from the repository root. %w", rootPath, err)
	}
	repository := options.Repository
	if repository == "" {
		if repository, err = git.FindRepositoryName(repo, rootPath); err != nil {
			return Result{}, fmt.Errorf("failed to find the repository name. Set it with --repository. %w", err)
		}
	}

	reply, err := r.fetch(repository, options)
	if err != nil {
		return Result{}, err
	}
	result := Result{
		Repository:    repository,
		RequestID:     reply.RequestID,
		PullRequestID: reply.PullRequestID,
		Status:        reply.Status,
		Fixes:         reply.Fixes,
		UpdatedFiles:  []string{},
	}
	if result.Fixes == nil {
		result.Fixes = []Fix{}
	}
	if err = checkPaths(reply.Files); err != nil {
		return result, err
	}
	if err = checkCommitted(repo, reply.Files); err != nil {
		return result, err
	}
	result.UpdatedFiles, err = write(rootPath, reply.Files)

	return result, err
}

func (r Remediator) fetch(repository string, options Options) (response, error) {
	query := url.Values{
		"repo":      {repository},
		"mode":      {modeCreateDirectly},
		"requestId": {options.RequestID},
	}
	if len(options.CVEs) > 0 {
		query.Set("cves", strings.Join(options.CVEs, ","))
	}

	res, err := r.DebClient.Get(RemediateUri+"?"+query.Encode(), "application/json")
	if err != nil {
		return response{}, fmt.Errorf("%w. %w", ErrRequest, err)
	}
	defer func() { _ = res.Body.Close() }()
	content, err := io.ReadAll(res.Body)
	if err != nil {
		return response{}, fmt.Errorf("%w. %w", ErrRequest, err)
	}
	if res.StatusCode != http.StatusOK {
		return response{}, fmt.Errorf("%w. Status code %d. %s", ErrRequest, res.StatusCode, truncate(string(content), maxErrorBodyLength))
	}

	var reply response
	if err = json.Unmarshal(content, &reply); err != nil {
		return response{}, fmt.Errorf("%w. %w", ErrInvalidResponse, err)
	}

	return reply, nil
}

// checkPaths rejects paths outside the repository, inside .git, or listed twice, so that a
// response can never write anywhere else.
func checkPaths(files []File) error {
	seen := map[string]bool{}
	for _, file := range files {
		local := filepath.FromSlash(file.Path)
		first, _, _ := strings.Cut(filepath.ToSlash(filepath.Clean(local)), "/")
		if !filepath.IsLocal(local) || first == ".git" {
			return fmt.Errorf("%w. Unsafe file path %q", ErrInvalidResponse, file.Path)
		}
		if seen[filepath.Clean(local)] {
			return fmt.Errorf("%w. File %q is listed twice", ErrInvalidResponse, file.Path)
		}
		seen[filepath.Clean(local)] = true
	}

	return nil
}

// checkCommitted makes sure no file to write has local changes, which writing would lose.
func checkCommitted(repo *goGit.Repository, files []File) error {
	if len(files) == 0 {
		return nil
	}
	worktree, err := repo.Worktree()
	if err != nil {
		return err
	}
	status, err := worktree.Status()
	if err != nil {
		return err
	}

	dirty := []string{}
	for _, file := range files {
		fileStatus, found := status[filepath.ToSlash(filepath.Clean(filepath.FromSlash(file.Path)))]
		if found && (fileStatus.Staging != goGit.Unmodified || fileStatus.Worktree != goGit.Unmodified) {
			dirty = append(dirty, file.Path)
		}
	}
	if len(dirty) > 0 {
		return fmt.Errorf("%w: %s. Commit or stash them, then run the command again", ErrUncommitted, strings.Join(dirty, ", "))
	}

	return nil
}

// write writes the files through an os.Root, which also refuses symlinks leading out of rootPath.
func write(rootPath string, files []File) ([]string, error) {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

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
		if err = root.WriteFile(local, []byte(file.Content), mode); err != nil {
			return written, writeError(file.Path, written, err)
		}
		written = append(written, file.Path)
	}

	return written, nil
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
