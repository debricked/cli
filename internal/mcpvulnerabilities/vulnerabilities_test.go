package mcpvulnerabilities

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/debricked/cli/internal/auth"
	"github.com/debricked/cli/internal/client"
	"github.com/debricked/cli/internal/remediation"
	"github.com/debricked/fortify-sca-mcp/v26/pkg/server"
	goGit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeClient answers every request with one response and records the request bodies.
type fakeClient struct {
	status int
	body   string
	err    error
	block  chan struct{}
	uris   []string
	bodies []map[string]any
}

func (c *fakeClient) answer(uri string, body *bytes.Buffer) (*http.Response, error) {
	if c.block != nil {
		<-c.block
	}
	c.uris = append(c.uris, uri)
	var decoded map[string]any
	_ = json.Unmarshal(body.Bytes(), &decoded)
	c.bodies = append(c.bodies, decoded)
	if c.err != nil {
		return nil, c.err
	}

	return &http.Response{StatusCode: c.status, Body: io.NopCloser(strings.NewReader(c.body))}, nil
}

func (c *fakeClient) Post(uri string, _ string, body *bytes.Buffer, _ int) (*http.Response, error) {
	return c.answer(uri, body)
}
func (c *fakeClient) PostOnce(uri string, _ string, body *bytes.Buffer) (*http.Response, error) {
	return c.answer(uri, body)
}
func (c *fakeClient) Get(string, string) (*http.Response, error) {
	return nil, errors.New("unexpected GET")
}
func (c *fakeClient) SetAccessToken(*string)             {}
func (c *fakeClient) IsEnterpriseCustomer(bool) bool     { return true }
func (c *fakeClient) Host() string                       { return "https://debricked.example" }
func (c *fakeClient) Authenticator() auth.IAuthenticator { return nil }

// newRepository commits web/package.json on main, with an origin remote holding credentials.
func newRepository(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	repo, err := goGit.PlainInitWithOptions(dir, &goGit.PlainInitOptions{
		InitOptions: goGit.InitOptions{DefaultBranch: "refs/heads/main"},
	})
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "web"), 0750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "web", "package.json"), []byte("{}\n"), 0600))
	worktree, err := repo.Worktree()
	require.NoError(t, err)
	_, err = worktree.Add("web")
	require.NoError(t, err)
	hash, err := worktree.Commit("init", &goGit.CommitOptions{Author: &object.Signature{Name: "t", Email: "t@example.com", When: time.Now()}})
	require.NoError(t, err)
	_, err = repo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{"https://user:secret-token@github.com/acme/app.git"}})
	require.NoError(t, err)

	return dir, hash.String()
}

func listBody(scannedHash string) string {
	return `{"status": "vulnerabilities_listed", "repositoryId": 1, "repositoryName": "acme/app", "matchedBy": "repositoryUrl",
		"branch": "main", "scannedCommit": {"hash": "` + scannedHash + `", "scannedAt": "2026-01-01T00:00:00+00:00"},
		"summary": {"total": 1, "critical": 1, "fixAvailable": 1, "fixInfoReady": true},
		"vulnerabilities": [{"cve": "CVE-2021-23337", "severity": "critical", "cvss": 9.8, "epss": null, "exploited": false,
			"package": "lodash", "version": "4.17.20", "files": ["web/package.json"],
			"fix": {"rootDependency": "lodash", "fromVersion": "4.17.20", "toVersion": "4.17.21", "type": "upgrade"}}],
		"truncated": false}`
}

func vulnerabilityCode(t *testing.T, err error) *server.VulnerabilityError {
	t.Helper()
	var vulnErr *server.VulnerabilityError
	require.ErrorAs(t, err, &vulnErr)

	return vulnErr
}

func TestListInfersTheRepositoryAndComparesTheScannedCommit(t *testing.T) {
	dir, head := newRepository(t)
	for _, test := range []struct {
		name    string
		scanned string
		stale   bool
	}{
		{name: "head scanned", scanned: head, stale: false},
		{name: "abbreviated head scanned", scanned: head[:12], stale: false},
		{name: "older commit scanned", scanned: "0123456789abcdef0123456789abcdef01234567", stale: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			debClient := &fakeClient{status: http.StatusOK, body: listBody(test.scanned)}
			service := &Service{DebClient: debClient}

			list, err := service.List(context.Background(), server.ListVulnerabilitiesRequest{
				Path: filepath.Join(dir, "web"), MinSeverity: "high", CVEs: []string{"CVE-2021-23337"},
			})

			require.NoError(t, err)
			assert.Equal(t, []string{ListURI}, debClient.uris)
			assert.Equal(t, map[string]any{
				"repositoryUrl": "https://github.com/acme/app.git", "repositoryName": "acme/app", "branch": "main",
				"minSeverity": "high", "cves": []any{"CVE-2021-23337"},
			}, debClient.bodies[0], "the remote's credentials must not be sent")
			assert.Equal(t, head, list.LocalCommit)
			assert.Equal(t, test.stale, list.IsStale)
			assert.Equal(t, "4.17.21", *list.Vulnerabilities[0].Fix.ToVersion)
		})
	}
}

func TestListWithARepositoryAndBranchSendsThemAsGiven(t *testing.T) {
	dir, _ := newRepository(t)
	debClient := &fakeClient{status: http.StatusOK, body: listBody("0123456789abcdef0123456789abcdef01234567")}

	list, err := (&Service{DebClient: debClient}).List(context.Background(), server.ListVulnerabilitiesRequest{
		Path: dir, Repository: "acme/other", Branch: "release",
	})

	require.NoError(t, err)
	assert.Equal(t, map[string]any{"repositoryName": "acme/other", "branch": "release"}, debClient.bodies[0])
	assert.False(t, list.IsStale, "another branch's scan is not compared with HEAD")
	assert.Empty(t, list.LocalCommit)
}

func TestListRefusesADirtyWorkingTreeBeforeContactingDebricked(t *testing.T) {
	dir, _ := newRepository(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "web", "package.json"), []byte("{\"changed\":1}\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new\n"), 0600))
	debClient := &fakeClient{status: http.StatusOK, body: listBody("x")}

	_, err := (&Service{DebClient: debClient}).List(context.Background(), server.ListVulnerabilitiesRequest{Path: dir, RequireCleanWorkingTree: true})

	vulnErr := vulnerabilityCode(t, err)
	assert.Equal(t, server.ErrorCodeWorkingTreeDirty, vulnErr.Code)
	assert.Equal(t, []string{"new.txt", "web/package.json"}, vulnErr.Files)
	assert.Empty(t, debClient.uris)
}

func TestListOutsideARepository(t *testing.T) {
	_, err := (&Service{DebClient: &fakeClient{}}).List(context.Background(), server.ListVulnerabilitiesRequest{Path: t.TempDir()})

	assert.Equal(t, server.ErrorCodeNotAGitRepository, vulnerabilityCode(t, err).Code)
}

func TestListOnADetachedHeadNeedsABranch(t *testing.T) {
	dir, head := newRepository(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte(head+"\n"), 0600))
	debClient := &fakeClient{status: http.StatusOK, body: listBody(head)}

	_, err := (&Service{DebClient: debClient}).List(context.Background(), server.ListVulnerabilitiesRequest{Path: dir})

	assert.Equal(t, server.ErrorCodeInvalidRequest, vulnerabilityCode(t, err).Code)
	assert.Empty(t, debClient.uris)
}

func TestListMapsDebrickedFailures(t *testing.T) {
	dir, _ := newRepository(t)
	for _, test := range []struct {
		name    string
		client  *fakeClient
		code    string
		message string
		auth    bool
	}{
		{name: "not scanned", client: &fakeClient{status: http.StatusNotFound,
			body: `{"status": "error", "errorCode": "REPOSITORY_NOT_SCANNED", "message": "No completed scan.", "retryable": false}`},
			code: server.ErrorCodeRepositoryNotScanned, message: "No completed scan."},
		{name: "invalid request", client: &fakeClient{status: http.StatusBadRequest,
			body: `{"status": "error", "errorCode": "INVALID_REQUEST", "message": "Invalid minSeverity.", "retryable": false}`},
			code: server.ErrorCodeInvalidRequest, message: "Invalid minSeverity."},
		{name: "server error", client: &fakeClient{status: http.StatusInternalServerError, body: `<html>secret stack trace</html>`},
			code: server.ErrorCodeVulnerabilitiesUnavailable, message: "Debricked answered with status 500."},
		{name: "invalid response", client: &fakeClient{status: http.StatusOK, body: `{"status": "other"}`},
			code: server.ErrorCodeVulnerabilitiesUnavailable},
		{name: "unauthorized", client: &fakeClient{err: client.ErrUnauthorized}, auth: true},
		{name: "forbidden", client: &fakeClient{err: client.ErrForbidden}, code: server.ErrorCodeAccessDenied},
		{name: "unreachable", client: &fakeClient{err: errors.New("dial tcp: secret.internal refused")},
			code: server.ErrorCodeVulnerabilitiesUnavailable, message: "Could not reach Debricked."},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := (&Service{DebClient: test.client}).List(context.Background(), server.ListVulnerabilitiesRequest{Path: dir})

			if test.auth {
				assert.ErrorIs(t, err, server.ErrAuthenticationRequired)

				return
			}
			vulnErr := vulnerabilityCode(t, err)
			assert.Equal(t, test.code, vulnErr.Code)
			if test.message != "" {
				assert.Equal(t, test.message, vulnErr.Message)
			}
		})
	}
}

func TestListTimesOut(t *testing.T) {
	dir, _ := newRepository(t)
	debClient := &fakeClient{status: http.StatusOK, body: listBody("x"), block: make(chan struct{})}
	defer close(debClient.block)

	_, err := (&Service{DebClient: debClient, ListTimeout: 10 * time.Millisecond}).List(context.Background(), server.ListVulnerabilitiesRequest{Path: dir})

	assert.Equal(t, server.ErrorCodeTimeout, vulnerabilityCode(t, err).Code)
}

func TestFixWritesFromTheRepositoryRoot(t *testing.T) {
	dir, _ := newRepository(t)
	debClient := &fakeClient{status: http.StatusOK, body: `{"success": true, "pullRequestId": 42, "commitMessage": "fix lodash",
		"updatedFiles": [{"path": "web/package.json", "contents": "{\"lodash\":\"4.17.21\"}\n"}, {"path": "web/it's new.lock", "contents": "lock\n"}],
		"notFixed": [{"cve": "CVE-2021-1", "reason": "no_fix_available"}]}`}
	service := &Service{DebClient: debClient, Remediator: remediation.Remediator{DebClient: debClient}}

	result, err := service.Fix(context.Background(), server.FixVulnerabilitiesRequest{
		Path: filepath.Join(dir, "web"), Repository: "acme/app", Branch: "main", CVEs: []string{"CVE-2021-23337", "CVE-2021-1"},
	})

	require.NoError(t, err)
	assert.Equal(t, map[string]any{"repo": "acme/app", "cves": "CVE-2021-23337,CVE-2021-1", "resolveAll": false, "branchName": "main"}, debClient.bodies[0])
	assert.Equal(t, &server.FixVulnerabilitiesResult{
		Repository:    "acme/app",
		Branch:        "main",
		UpdatedFiles:  []string{"web/package.json", "web/it's new.lock"},
		NotFixed:      []server.NotFixedVulnerability{{CVE: "CVE-2021-1", Reason: "no_fix_available"}},
		PullRequestID: 42,
		CommitMessage: "fix lodash",
		UndoCommand: "git -C " + shellQuote(dir) + " checkout -- web/package.json && git -C " + shellQuote(dir) +
			` clean -f -- 'web/it'\''s new.lock'`,
	}, result)
	written, err := os.ReadFile(filepath.Join(dir, "web", "package.json")) //nolint:gosec // test reads the file it created
	require.NoError(t, err)
	assert.Equal(t, "{\"lodash\":\"4.17.21\"}\n", string(written))
}

// failingRemediator returns a fixed result and error.
type failingRemediator struct {
	result remediation.Result
	err    error
}

func (r failingRemediator) Remediate(remediation.Options) (remediation.Result, error) {
	return r.result, r.err
}

func TestFixMapsFailuresAndKeepsWhatWasDone(t *testing.T) {
	dir, _ := newRepository(t)
	for _, test := range []struct {
		name   string
		result remediation.Result
		err    error
		code   string
		cause  string
		auth   bool
	}{
		{name: "unsafe response after the pull request", result: remediation.Result{PullRequestID: 7, UpdatedFiles: []string{}},
			err: fmt.Errorf("%w. Unsafe file path", remediation.ErrInvalidResponse), code: server.ErrorCodeRemediationFailed},
		{name: "dirty", err: remediation.ErrUncommitted, code: server.ErrorCodeWorkingTreeDirty},
		{name: "unauthorized", err: errors.Join(remediation.ErrRequest, client.ErrUnauthorized), auth: true},
		{name: "partial write", result: remediation.Result{PullRequestID: 7, UpdatedFiles: []string{"web/package.json"}},
			err: errors.New("failed to write web/b.json"), code: server.ErrorCodeRemediationFailed},
		{name: "unclassified failure keeps its cause", err: errors.New(`invalid repository "app". Use the form owner/name`),
			code: server.ErrorCodeRemediationFailed, cause: `invalid repository "app"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := &Service{Remediator: failingRemediator{result: test.result, err: test.err}}

			result, err := service.Fix(context.Background(), server.FixVulnerabilitiesRequest{Path: dir, All: true})

			require.NotNil(t, result)
			assert.Equal(t, test.result.PullRequestID, result.PullRequestID)
			if test.auth {
				assert.ErrorIs(t, err, server.ErrAuthenticationRequired)

				return
			}
			assert.Equal(t, test.code, vulnerabilityCode(t, err).Code)
			assert.Contains(t, vulnerabilityCode(t, err).Message, test.cause)
			if len(test.result.UpdatedFiles) > 0 {
				assert.Equal(t, "git -C "+shellQuote(dir)+" checkout -- web/package.json", result.UndoCommand)
			}
		})
	}
}

func TestWithoutCredentials(t *testing.T) {
	assert.Equal(t, "https://github.com/acme/app.git", withoutCredentials("https://x-access-token:ghp_1@github.com/acme/app.git"))
	assert.Equal(t, "https://github.com/acme/app.git", withoutCredentials("https://ghp_1@github.com/acme/app.git"))
	assert.Equal(t, "ssh://git@github.com/acme/app.git", withoutCredentials("ssh://git:pw@github.com/acme/app.git"))
	assert.Equal(t, "git@github.com:acme/app.git", withoutCredentials("git@github.com:acme/app.git"))
}
