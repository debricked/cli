package remediation

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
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

// fakeClient answers GET requests with one response and records the URIs.
type fakeClient struct {
	status int
	body   string
	err    error
	uris   []string
}

func (c *fakeClient) Get(uri string, _ string) (*http.Response, error) {
	c.uris = append(c.uris, uri)
	if c.err != nil {
		return nil, c.err
	}

	return &http.Response{StatusCode: c.status, Body: io.NopCloser(strings.NewReader(c.body))}, nil
}
func (c *fakeClient) Post(string, string, *bytes.Buffer, int) (*http.Response, error) {
	return nil, errors.New("unexpected POST")
}
func (c *fakeClient) SetAccessToken(*string)             {}
func (c *fakeClient) IsEnterpriseCustomer(bool) bool     { return true }
func (c *fakeClient) Host() string                       { return "https://debricked.example" }
func (c *fakeClient) Authenticator() auth.IAuthenticator { return nil }

const okBody = `{
  "requestId": "abc123",
  "pullRequestId": 123,
  "status": "STARTED",
  "fixes": [{"cve": "CVE-2021-23337", "package": "lodash", "currentVersion": "4.17.20", "fixedVersion": "4.17.21", "files": ["web/package.json", "web/package-lock.json"]}],
  "files": [
    {"path": "web/package.json", "content": "{\"lodash\":\"4.17.21\"}\n"},
    {"path": "web/package-lock.json", "content": "{\"lock\":2}\n"}
  ]
}`

// newRepository commits web/package.json and web/package-lock.json in a new repository.
func newRepository(t *testing.T) (string, *goGit.Repository) {
	t.Helper()
	dir := t.TempDir()
	repo, err := goGit.PlainInit(dir, false)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "web"), 0750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "web", "package.json"), []byte("{\"lodash\":\"4.17.20\"}\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "web", "package-lock.json"), []byte("{\"lock\":1}\n"), 0600))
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
		RootPath: dir, Repository: "acme/app", RequestID: "abc123", CVEs: []string{"CVE-2021-23337", "CVE-2021-1"},
	})

	require.NoError(t, err)
	assert.Equal(t, 123, result.PullRequestID)
	assert.Equal(t, "STARTED", result.Status)
	assert.Equal(t, "acme/app", result.Repository)
	assert.Equal(t, []string{"web/package.json", "web/package-lock.json"}, result.UpdatedFiles)
	assert.Equal(t, "lodash", result.Fixes[0].Package)
	assert.Equal(t, "{\"lodash\":\"4.17.21\"}\n", read(t, dir, "web/package.json"))
	assert.Equal(t, "{\"lock\":2}\n", read(t, dir, "web/package-lock.json"))
	info, err := os.Stat(filepath.Join(dir, "web", "package.json"))
	require.NoError(t, err)
	// Windows has no Unix permission bits.
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0600), info.Mode().Perm(), "the file mode is kept")
	}

	require.Len(t, debClient.uris, 1)
	uri, err := url.Parse(debClient.uris[0])
	require.NoError(t, err)
	assert.Equal(t, RemediateUri, uri.Path)
	assert.Equal(t, url.Values{
		"repo":      {"acme/app"},
		"mode":      {"create_directly"},
		"requestId": {"abc123"},
		"cves":      {"CVE-2021-23337,CVE-2021-1"},
	}, uri.Query())
}

func TestRemediateReadsTheRepositoryFromTheRemote(t *testing.T) {
	dir, repo := newRepository(t)
	_, err := repo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{"https://github.com/acme/app.git"}})
	require.NoError(t, err)
	debClient := &fakeClient{status: http.StatusOK, body: `{"pullRequestId": 1}`}

	result, err := Remediator{DebClient: debClient}.Remediate(Options{RootPath: dir, RequestID: "abc123"})

	require.NoError(t, err)
	assert.Equal(t, "acme/app", result.Repository)
	assert.Contains(t, debClient.uris[0], "repo=acme%2Fapp")
	assert.NotContains(t, debClient.uris[0], "cves=")
	assert.Empty(t, result.UpdatedFiles)
}

func TestRemediateNeedsARequestID(t *testing.T) {
	debClient := &fakeClient{}

	_, err := Remediator{DebClient: debClient}.Remediate(Options{RootPath: t.TempDir(), Repository: "acme/app"})

	assert.ErrorIs(t, err, ErrNoRequestID)
	assert.Empty(t, debClient.uris)
}

func TestRemediateRefusesUncommittedFiles(t *testing.T) {
	dir, _ := newRepository(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "web", "package-lock.json"), []byte("local edit\n"), 0600))

	result, err := Remediator{DebClient: &fakeClient{status: http.StatusOK, body: okBody}}.Remediate(Options{RootPath: dir, Repository: "acme/app", RequestID: "abc123"})

	assert.ErrorIs(t, err, ErrUncommitted)
	assert.ErrorContains(t, err, "web/package-lock.json")
	assert.Equal(t, 123, result.PullRequestID, "the pull request ID is still reported")
	assert.Equal(t, "{\"lodash\":\"4.17.20\"}\n", read(t, dir, "web/package.json"), "nothing is written")
	assert.Equal(t, "local edit\n", read(t, dir, "web/package-lock.json"))
}

func TestRemediateRejectsUnsafePaths(t *testing.T) {
	for _, path := range []string{"../outside.json", "/etc/passwd", ".git/config", "web/../../outside.json", ""} {
		t.Run(path, func(t *testing.T) {
			dir, _ := newRepository(t)
			body := `{"files": [{"path": "web/package.json", "content": "x"}, {"path": "` + path + `", "content": "x"}]}`

			_, err := Remediator{DebClient: &fakeClient{status: http.StatusOK, body: body}}.Remediate(Options{RootPath: dir, Repository: "acme/app", RequestID: "abc123"})

			assert.ErrorIs(t, err, ErrInvalidResponse)
			assert.Equal(t, "{\"lodash\":\"4.17.20\"}\n", read(t, dir, "web/package.json"), "nothing is written")
		})
	}
}

func TestRemediateRejectsDuplicatePaths(t *testing.T) {
	dir, _ := newRepository(t)
	body := `{"files": [{"path": "web/package.json", "content": "a"}, {"path": "web/./package.json", "content": "b"}]}`

	_, err := Remediator{DebClient: &fakeClient{status: http.StatusOK, body: body}}.Remediate(Options{RootPath: dir, Repository: "acme/app", RequestID: "abc123"})

	assert.ErrorIs(t, err, ErrInvalidResponse)
	assert.ErrorContains(t, err, "listed twice")
}

func TestRemediateDoesNotFollowSymlinksOutOfTheRepository(t *testing.T) {
	dir, _ := newRepository(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Skipf("cannot create symlinks here: %s", err)
	}
	body := `{"files": [{"path": "link/package.json", "content": "x"}]}`

	_, err := Remediator{DebClient: &fakeClient{status: http.StatusOK, body: body}}.Remediate(Options{RootPath: dir, Repository: "acme/app", RequestID: "abc123"})

	assert.Error(t, err)
	assert.NoFileExists(t, filepath.Join(outside, "package.json"))
}

func TestRemediateRequestErrors(t *testing.T) {
	dir, _ := newRepository(t)
	options := Options{RootPath: dir, Repository: "acme/app", RequestID: "abc123"}

	_, err := Remediator{DebClient: &fakeClient{status: http.StatusNotFound, body: `{"message":"unknown request ID"}`}}.Remediate(options)
	assert.ErrorIs(t, err, ErrRequest)
	assert.ErrorContains(t, err, "Status code 404")
	assert.ErrorContains(t, err, "unknown request ID")

	_, err = Remediator{DebClient: &fakeClient{err: errors.New("no response")}}.Remediate(options)
	assert.ErrorIs(t, err, ErrRequest)

	_, err = Remediator{DebClient: &fakeClient{status: http.StatusOK, body: "<html>"}}.Remediate(options)
	assert.ErrorIs(t, err, ErrInvalidResponse)
}

func TestRemediateOutsideARepository(t *testing.T) {
	_, err := Remediator{DebClient: &fakeClient{}}.Remediate(Options{RootPath: t.TempDir(), RequestID: "abc123"})

	assert.ErrorContains(t, err, "no git repository")
}
