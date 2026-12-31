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
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/debricked/cli/internal/auth"
	goGit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeClient answers POST requests with one response and records the request bodies.
type fakeClient struct {
	status int
	body   string
	err    error
	uris   []string
	bodies []map[string]any
}

func (c *fakeClient) PostOnce(uri string, contentType string, body *bytes.Buffer) (*http.Response, error) {
	c.uris = append(c.uris, uri)
	var decoded map[string]any
	if contentType == "application/json" {
		_ = json.Unmarshal(body.Bytes(), &decoded)
	}
	c.bodies = append(c.bodies, decoded)
	if c.err != nil {
		return nil, c.err
	}

	return &http.Response{StatusCode: c.status, Body: io.NopCloser(strings.NewReader(c.body))}, nil
}

// Post is not used: a retried request could record the pull request twice.
func (c *fakeClient) Post(string, string, *bytes.Buffer, int) (*http.Response, error) {
	return nil, errors.New("unexpected retried POST")
}
func (c *fakeClient) Get(string, string) (*http.Response, error) {
	return nil, errors.New("unexpected GET")
}
func (c *fakeClient) SetAccessToken(*string)             {}
func (c *fakeClient) IsEnterpriseCustomer(bool) bool     { return true }
func (c *fakeClient) Host() string                       { return "https://debricked.example" }
func (c *fakeClient) Authenticator() auth.IAuthenticator { return nil }

const okBody = `{
  "success": true,
  "recommendedVersion": "4.17.21",
  "updatedFiles": [
    {"path": "web/package.json", "contents": "{\"lodash\":\"4.17.21\"}\n"},
    {"path": "web/package-lock.json", "contents": "{\"lock\":2}\n"}
  ],
  "commitMessage": "chore: bump lodash to 4.17.21 to fix CVE-2021-23337",
  "pullRequestId": 42,
  "executionTimeMs": 250
}`

// newRepository commits web/package.json, web/package-lock.json and web/other.txt in a new repository.
func newRepository(t *testing.T) (string, *goGit.Repository) {
	t.Helper()
	dir := t.TempDir()
	repo, err := goGit.PlainInit(dir, false)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "web"), 0750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "web", "package.json"), []byte("{\"lodash\":\"4.17.20\"}\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "web", "package-lock.json"), []byte("{\"lock\":1}\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "web", "other.txt"), []byte("unrelated\n"), 0600))
	worktree, err := repo.Worktree()
	require.NoError(t, err)
	_, err = worktree.Add("web")
	require.NoError(t, err)
	_, err = worktree.Commit("init", &goGit.CommitOptions{Author: &object.Signature{Name: "t", Email: "t@example.com", When: time.Now()}})
	require.NoError(t, err)

	return dir, repo
}

func read(t *testing.T, dir string, path string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path))) //nolint:gosec // test reads files it created
	require.NoError(t, err)

	return string(content)
}

func TestRemediateWritesTheFiles(t *testing.T) {
	dir, _ := newRepository(t)
	debClient := &fakeClient{status: http.StatusOK, body: okBody}

	result, err := Remediator{DebClient: debClient}.Remediate(Options{
		RootPath: dir, Repository: "acme/app", CVEs: []string{"CVE-2021-23337", " CVE-2021-1 ", ""},
	})

	require.NoError(t, err)
	assert.Equal(t, Result{
		Repository:         "acme/app",
		Branch:             "master",
		PullRequestID:      42,
		RecommendedVersion: "4.17.21",
		CommitMessage:      "chore: bump lodash to 4.17.21 to fix CVE-2021-23337",
		UpdatedFiles:       []string{"web/package.json", "web/package-lock.json"},
	}, result)
	assert.Equal(t, "{\"lodash\":\"4.17.21\"}\n", read(t, dir, "web/package.json"))
	assert.Equal(t, "{\"lock\":2}\n", read(t, dir, "web/package-lock.json"))
	info, err := os.Stat(filepath.Join(dir, "web", "package.json"))
	require.NoError(t, err)
	// Windows has no Unix permission bits.
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0600), info.Mode().Perm(), "the file mode is kept")
	}

	assert.Equal(t, []string{RemediateUri}, debClient.uris)
	assert.Equal(t, map[string]any{
		"repo":       "acme/app",
		"cves":       "CVE-2021-23337,CVE-2021-1",
		"resolveAll": false,
		"branchName": "master",
	}, debClient.bodies[0])
}

func TestRemediateReportsTheVulnerabilitiesNotFixed(t *testing.T) {
	dir, _ := newRepository(t)
	debClient := &fakeClient{status: http.StatusOK, body: `{"success": true, "updatedFiles": [], "pullRequestId": 3,
		"notFixed": [{"cve": "CVE-2021-1", "reason": "no_fix_available"}]}`}

	result, err := Remediator{DebClient: debClient}.Remediate(Options{RootPath: dir, Repository: "acme/app", CVEs: []string{"CVE-2021-1"}})

	require.NoError(t, err)
	assert.Equal(t, []NotFixed{{CVE: "CVE-2021-1", Reason: "no_fix_available"}}, result.NotFixed)
	encoded, err := json.Marshal(Result{})
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "notFixed", "the remediate output is unchanged without notFixed")
}

func TestRemediateAllReadsTheRepositoryFromTheRemote(t *testing.T) {
	dir, repo := newRepository(t)
	_, err := repo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{"https://gitlab.com/group/sub/app.git"}})
	require.NoError(t, err)
	debClient := &fakeClient{status: http.StatusCreated, body: `{"success": true, "updatedFiles": [], "pullRequestId": 1}`}

	result, err := Remediator{DebClient: debClient}.Remediate(Options{RootPath: dir, All: true})

	require.NoError(t, err)
	assert.Equal(t, "group/sub/app", result.Repository)
	assert.Equal(t, map[string]any{"repo": "group/sub/app", "resolveAll": true, "branchName": "master"}, debClient.bodies[0])
	assert.Empty(t, result.UpdatedFiles)
}

func TestRemediateSendsTheGivenBranch(t *testing.T) {
	dir, _ := newRepository(t)
	debClient := &fakeClient{status: http.StatusOK, body: `{"success": true, "updatedFiles": []}`}

	result, err := Remediator{DebClient: debClient}.Remediate(Options{RootPath: dir, Repository: "acme/app", All: true, Branch: " release/1.x "})

	require.NoError(t, err)
	assert.Equal(t, "release/1.x", result.Branch)
	assert.Equal(t, "release/1.x", debClient.bodies[0]["branchName"])
}

func TestRemediateOmitsTheBranchOnDetachedHead(t *testing.T) {
	dir, repo := newRepository(t)
	head, err := repo.Head()
	require.NoError(t, err)
	worktree, err := repo.Worktree()
	require.NoError(t, err)
	require.NoError(t, worktree.Checkout(&goGit.CheckoutOptions{Hash: head.Hash()}))
	debClient := &fakeClient{status: http.StatusOK, body: `{"success": true, "updatedFiles": []}`}

	result, err := Remediator{DebClient: debClient}.Remediate(Options{RootPath: dir, Repository: "acme/app", All: true})

	require.NoError(t, err)
	assert.Empty(t, result.Branch)
	assert.Equal(t, map[string]any{"repo": "acme/app", "resolveAll": true}, debClient.bodies[0])
}

func TestRemediateNeedsCVEsOrAll(t *testing.T) {
	debClient := &fakeClient{}
	remediator := Remediator{DebClient: debClient}

	_, err := remediator.Remediate(Options{Repository: "acme/app", CVEs: []string{" ", ""}})
	assert.ErrorIs(t, err, ErrNoTarget)

	_, err = remediator.Remediate(Options{Repository: "acme/app", CVEs: []string{"CVE-2021-1"}, All: true})
	assert.ErrorIs(t, err, ErrBothTargets)
	assert.Empty(t, debClient.uris)
}

func TestRemediateNeedsOwnerAndName(t *testing.T) {
	dir, _ := newRepository(t)
	for _, repository := range []string{"app", "/app", "acme/"} {
		debClient := &fakeClient{}

		_, err := Remediator{DebClient: debClient}.Remediate(Options{RootPath: dir, Repository: repository, All: true})

		assert.ErrorContains(t, err, "Use the form owner/name", repository)
		assert.Empty(t, debClient.uris)
	}
}

func TestRemediateStopsOnUncommittedChanges(t *testing.T) {
	cases := map[string]func(t *testing.T, dir string, repo *goGit.Repository){
		"modified file the fixes do not touch": func(t *testing.T, dir string, _ *goGit.Repository) {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "web", "other.txt"), []byte("edited\n"), 0600))
		},
		"modified file the fixes update": func(t *testing.T, dir string, _ *goGit.Repository) {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "web", "package-lock.json"), []byte("local edit\n"), 0600))
		},
		"staged new file": func(t *testing.T, dir string, repo *goGit.Repository) {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new\n"), 0600))
			worktree, err := repo.Worktree()
			require.NoError(t, err)
			_, err = worktree.Add("new.txt")
			require.NoError(t, err)
		},
		"deleted file": func(t *testing.T, dir string, _ *goGit.Repository) {
			require.NoError(t, os.Remove(filepath.Join(dir, "web", "other.txt")))
		},
		"untracked file": func(t *testing.T, dir string, _ *goGit.Repository) {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "debricked.fingerprints.txt"), []byte("x\n"), 0600))
		},
	}

	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			dir, repo := newRepository(t)
			change(t, dir, repo)
			debClient := &fakeClient{status: http.StatusOK, body: okBody}

			result, err := Remediator{DebClient: debClient}.Remediate(Options{RootPath: dir, Repository: "acme/app", All: true})

			assert.ErrorIs(t, err, ErrUncommitted)
			assert.ErrorContains(t, err, "Commit, stash or remove them")
			assert.Empty(t, debClient.uris, "Debricked is not contacted, so no pull request is recorded")
			assert.Equal(t, Result{}, result)
			assert.Equal(t, "{\"lodash\":\"4.17.20\"}\n", read(t, dir, "web/package.json"), "nothing is written")
		})
	}
}

func TestRemediateListsAtMostTenChangedFiles(t *testing.T) {
	dir, repo := newRepository(t)
	worktree, err := repo.Worktree()
	require.NoError(t, err)
	for i := 0; i < 12; i++ {
		name := fmt.Sprintf("file%02d.txt", i)
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("x\n"), 0600))
		_, err = worktree.Add(name)
		require.NoError(t, err)
	}

	_, err = Remediator{DebClient: &fakeClient{}}.Remediate(Options{RootPath: dir, Repository: "acme/app", All: true})

	assert.ErrorContains(t, err, "file00.txt, file01.txt")
	assert.ErrorContains(t, err, "file09.txt and 2 more")
	assert.NotContains(t, err.Error(), "file10.txt")
}

func TestRemediateAllowsIgnoredFiles(t *testing.T) {
	dir, _ := newRepository(t)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git", "info"), 0750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "info", "exclude"), []byte("*.log\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "debug.log"), []byte("x\n"), 0600))
	debClient := &fakeClient{status: http.StatusOK, body: okBody}

	result, err := Remediator{DebClient: debClient}.Remediate(Options{RootPath: dir, Repository: "acme/app", All: true})

	require.NoError(t, err)
	assert.Len(t, result.UpdatedFiles, 2)
}

func TestChangedFiles(t *testing.T) {
	dir, repo := newRepository(t)
	worktree, err := repo.Worktree()
	require.NoError(t, err)
	_, err = worktree.Move("web/other.txt", "web/renamed.txt")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "web", "package.json"), []byte("edited\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "new file.txt"), []byte("x\n"), 0600))

	fromGit, err := ChangedFiles(dir)
	require.NoError(t, err)

	sort.Strings(fromGit)
	assert.Equal(t, []string{"new file.txt", "web/package.json", "web/renamed.txt"}, fromGit, "a rename is listed once, by its new path")
}

func TestRemediateNeedsGit(t *testing.T) {
	dir, _ := newRepository(t)
	t.Setenv("PATH", t.TempDir())
	debClient := &fakeClient{status: http.StatusOK, body: okBody}

	_, err := Remediator{DebClient: debClient}.Remediate(Options{RootPath: dir, Repository: "acme/app", All: true})

	assert.ErrorIs(t, err, ErrNoGit)
	assert.Empty(t, debClient.uris)
}

func TestGitStatusOutsideARepository(t *testing.T) {
	_, err := ChangedFiles(t.TempDir())

	assert.ErrorContains(t, err, "failed to read the git status")
}

func TestRemediateRejectsUnsafePaths(t *testing.T) {
	for _, path := range []string{
		"../outside.json", "/etc/passwd", ".git/config", "web/../../outside.json", "",
		".GIT/hooks/post-checkout", ".Git/config", "libs/foo/.git/hooks/pre-commit", "libs/.GIT/config",
		".git./config", ".git /config", ".git::$INDEX_ALLOCATION/config", "GIT~1/config",
		".", "web/..", "web/",
	} {
		t.Run(path, func(t *testing.T) {
			dir, _ := newRepository(t)
			body := `{"success": true, "updatedFiles": [{"path": "web/package.json", "contents": "x"}, {"path": "` + path + `", "contents": "x"}]}`

			_, err := Remediator{DebClient: &fakeClient{status: http.StatusOK, body: body}}.Remediate(Options{RootPath: dir, Repository: "acme/app", All: true})

			assert.ErrorIs(t, err, ErrInvalidResponse)
			assert.Equal(t, "{\"lodash\":\"4.17.20\"}\n", read(t, dir, "web/package.json"), "nothing is written")
		})
	}
}

func TestRemediateRejectsDuplicatePaths(t *testing.T) {
	dir, _ := newRepository(t)
	body := `{"success": true, "updatedFiles": [{"path": "web/package.json", "contents": "a"}, {"path": "web/./package.json", "contents": "b"}]}`

	_, err := Remediator{DebClient: &fakeClient{status: http.StatusOK, body: body}}.Remediate(Options{RootPath: dir, Repository: "acme/app", All: true})

	assert.ErrorIs(t, err, ErrInvalidResponse)
	assert.ErrorContains(t, err, "listed twice")
}

func TestRemediateRejectsDuplicatePathsInAnyCase(t *testing.T) {
	dir, _ := newRepository(t)
	body := `{"success": true, "updatedFiles": [{"path": "web/package.json", "contents": "a"}, {"path": "WEB/Package.json", "contents": "b"}]}`

	_, err := Remediator{DebClient: &fakeClient{status: http.StatusOK, body: body}}.Remediate(Options{RootPath: dir, Repository: "acme/app", All: true})

	assert.ErrorContains(t, err, "listed twice")
}

func TestRemediateAllowsNamesThatOnlyLookLikeGit(t *testing.T) {
	dir, _ := newRepository(t)
	body := `{"success": true, "updatedFiles": [{"path": "web/.gitignore", "contents": "a"}, {"path": "web/.github/x.yml", "contents": "b"}]}`

	result, err := Remediator{DebClient: &fakeClient{status: http.StatusOK, body: body}}.Remediate(Options{RootPath: dir, Repository: "acme/app", All: true})

	require.NoError(t, err)
	assert.Len(t, result.UpdatedFiles, 2)
}

func TestRemediateChecksEveryTargetBeforeWriting(t *testing.T) {
	cases := map[string]string{
		"a directory":             "web",
		"a file as a parent path": "web/package.json/nested.json",
	}
	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			dir, _ := newRepository(t)
			body := `{"success": true, "pullRequestId": 7, "updatedFiles": [{"path": "web/package-lock.json", "contents": "x"}, {"path": "` + path + `", "contents": "x"}]}`

			result, err := Remediator{DebClient: &fakeClient{status: http.StatusOK, body: body}}.Remediate(Options{RootPath: dir, Repository: "acme/app", All: true})

			assert.ErrorIs(t, err, ErrInvalidResponse)
			assert.Empty(t, result.UpdatedFiles)
			assert.Equal(t, 7, result.PullRequestID, "the pull request id is kept for the error message")
			assert.Equal(t, "{\"lock\":1}\n", read(t, dir, "web/package-lock.json"), "nothing is written")
		})
	}
}

func TestChangedFilesWithAWorktreeRename(t *testing.T) {
	dir, _ := newRepository(t)
	require.NoError(t, os.Rename(filepath.Join(dir, "web", "other.txt"), filepath.Join(dir, "web", "moved.txt")))
	command := exec.Command("git", "add", "--intent-to-add", "web/moved.txt")
	command.Dir = dir
	output, err := command.CombinedOutput()
	require.NoError(t, err, string(output))

	changed, err := ChangedFiles(dir)

	require.NoError(t, err)
	sort.Strings(changed)
	assert.Equal(t, []string{"web/moved.txt"}, changed, "the original path is not read as its own entry")
}

func TestRemediateDoesNotFollowSymlinksOutOfTheRepository(t *testing.T) {
	dir, _ := newRepository(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Skipf("cannot create symlinks here: %s", err)
	}
	body := `{"success": true, "updatedFiles": [{"path": "link/package.json", "contents": "x"}]}`

	_, err := Remediator{DebClient: &fakeClient{status: http.StatusOK, body: body}}.Remediate(Options{RootPath: dir, Repository: "acme/app", All: true})

	assert.Error(t, err)
	assert.NoFileExists(t, filepath.Join(outside, "package.json"))
}

func TestRemediateRequestErrors(t *testing.T) {
	dir, _ := newRepository(t)
	options := Options{RootPath: dir, Repository: "acme/app", CVEs: []string{"CVE-2021-1"}}
	cases := map[string]struct {
		client  *fakeClient
		wantErr error
		wantMsg string
	}{
		"repository not found": {
			client:  &fakeClient{status: http.StatusBadRequest, body: `{"success": false, "error": "Repository acme/app not found", "executionTimeMs": 15}`},
			wantErr: ErrRequest, wantMsg: "Repository acme/app not found",
		},
		"validation": {
			client:  &fakeClient{status: http.StatusBadRequest, body: `{"errors": ["owner is required", "repo is required"]}`},
			wantErr: ErrRequest, wantMsg: "owner is required. repo is required",
		},
		"success false with 200": {
			client:  &fakeClient{status: http.StatusOK, body: `{"success": false, "error": "No safe version available for all vulnerabilities"}`},
			wantErr: ErrRequest, wantMsg: "No safe version available",
		},
		"server error": {
			client:  &fakeClient{status: http.StatusInternalServerError, body: `<html>oops</html>`},
			wantErr: ErrRequest, wantMsg: "Status code 500. <html>oops</html>",
		},
		"no response": {
			client:  &fakeClient{err: errors.New("no response")},
			wantErr: ErrRequest, wantMsg: "no response",
		},
		"malformed success": {
			client:  &fakeClient{status: http.StatusOK, body: "<html>"},
			wantErr: ErrInvalidResponse,
		},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Remediator{DebClient: c.client}.Remediate(options)

			assert.ErrorIs(t, err, c.wantErr)
			assert.ErrorContains(t, err, c.wantMsg)
		})
	}
}

func TestRemediateOutsideARepository(t *testing.T) {
	_, err := Remediator{DebClient: &fakeClient{}}.Remediate(Options{RootPath: t.TempDir(), All: true})

	assert.ErrorContains(t, err, "no git repository")
}
