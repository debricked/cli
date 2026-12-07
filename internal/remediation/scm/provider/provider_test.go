package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const testToken = "secret-token-123"

type recordedRequest struct {
	method string
	uri    string
	header http.Header
	body   map[string]any
}

// fakeAPI answers each request with the handler registered for "METHOD path" and records it.
type fakeAPI struct {
	server   *httptest.Server
	requests []recordedRequest
	handlers map[string]func(w http.ResponseWriter, r *http.Request)
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	api := &fakeAPI{handlers: map[string]func(w http.ResponseWriter, r *http.Request){}}
	api.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorded := recordedRequest{method: r.Method, uri: r.URL.RequestURI(), header: r.Header.Clone()}
		if content, _ := io.ReadAll(r.Body); len(content) > 0 {
			_ = json.Unmarshal(content, &recorded.body)
		}
		api.requests = append(api.requests, recorded)
		handler, found := api.handlers[r.Method+" "+r.URL.EscapedPath()]
		if !found {
			http.Error(w, "unexpected "+r.Method+" "+r.URL.RequestURI(), http.StatusNotFound)

			return
		}
		handler(w, r)
	}))
	t.Cleanup(api.server.Close)

	return api
}

func (a *fakeAPI) on(method string, path string, handler func(w http.ResponseWriter, r *http.Request)) {
	a.handlers[method+" "+path] = handler
}

func jsonResponse(status int, body string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestGitHubListOpenFollowsPages(t *testing.T) {
	api := newFakeAPI(t)
	api.on(http.MethodGet, "/repos/org/web/pulls", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			jsonResponse(200, `[{"number":2,"head":{"ref":"b","repo":{"full_name":"org/web"}},"base":{"ref":"main","repo":{"full_name":"org/web"}},"state":"open","html_url":"u2"}]`)(w, r)

			return
		}
		w.Header().Set("Link", "<"+api.server.URL+"/repos/org/web/pulls?state=open&page=2>; rel=\"next\"")
		jsonResponse(200, `[`+
			`{"number":1,"head":{"ref":"a","repo":{"full_name":"Org/Web"}},"base":{"ref":"main","repo":{"full_name":"org/web"}},"title":"t","body":"b","state":"open","html_url":"u1"},`+
			`{"number":5,"head":{"ref":"a","repo":{"full_name":"fork/web"}},"base":{"ref":"main","repo":{"full_name":"org/web"}},"state":"open"},`+
			`{"number":6,"head":{"ref":"a","repo":null},"base":{"ref":"main","repo":{"full_name":"org/web"}},"state":"open"}`+
			`]`)(w, r)
	})

	prs, err := NewGitHub(api.server.URL, "org/web", testToken).ListOpen(context.Background(), "main")

	assert.NoError(t, err)
	assert.Equal(t, []PR{
		{Number: 1, HeadRef: "a", BaseRef: "main", Title: "t", Body: "b", State: "open", URL: "u1"},
		{Number: 2, HeadRef: "b", BaseRef: "main", State: "open", URL: "u2"},
	}, prs)
	assert.Equal(t, "/repos/org/web/pulls?state=open&per_page=100&base=main", api.requests[0].uri)
	assert.Equal(t, "Bearer "+testToken, api.requests[0].header.Get("Authorization"))
}

func TestGitHubCreateUpdateClose(t *testing.T) {
	api := newFakeAPI(t)
	api.on(http.MethodPost, "/repos/org/web/pulls", jsonResponse(201, `{"number":7,"head":{"ref":"fix"},"base":{"ref":"main"},"state":"open","html_url":"https://github.com/org/web/pull/7"}`))
	api.on(http.MethodPatch, "/repos/org/web/pulls/7", jsonResponse(200, `{}`))
	github := NewGitHub(api.server.URL, "org/web", testToken)

	pr, err := github.Create(context.Background(), "fix", "main", "title", "body")
	assert.NoError(t, err)
	assert.Equal(t, "https://github.com/org/web/pull/7", pr.URL)
	assert.NoError(t, github.Update(context.Background(), 7, "new title", "new body"))
	assert.NoError(t, github.Close(context.Background(), 7))

	assert.Equal(t, map[string]any{"head": "fix", "base": "main", "title": "title", "body": "body"}, api.requests[0].body)
	assert.Equal(t, map[string]any{"title": "new title", "body": "new body"}, api.requests[1].body)
	assert.Equal(t, map[string]any{"state": "closed"}, api.requests[2].body)
}

func TestGitLabListCreateUpdateClose(t *testing.T) {
	api := newFakeAPI(t)
	const path = "/projects/group%2Fsub%2Fweb/merge_requests"
	api.on(http.MethodGet, path, jsonResponse(200, `[`+
		`{"iid":3,"source_project_id":9,"target_project_id":9,"source_branch":"fix","target_branch":"main","title":"t","description":"d","state":"opened","web_url":"u3"},`+
		`{"iid":8,"source_project_id":77,"target_project_id":9,"source_branch":"fix","target_branch":"main","state":"opened"}`+
		`]`))
	api.on(http.MethodPost, path, jsonResponse(201, `{"iid":4,"source_branch":"fix2","target_branch":"main","state":"opened","web_url":"u4"}`))
	api.on(http.MethodPut, path+"/3", jsonResponse(200, `{}`))
	gitlab := NewGitLab(api.server.URL, "group/sub/web", testToken)

	prs, err := gitlab.ListOpen(context.Background(), "main")
	assert.NoError(t, err)
	assert.Equal(t, []PR{{Number: 3, HeadRef: "fix", BaseRef: "main", Title: "t", Body: "d", State: "open", URL: "u3"}}, prs)
	pr, err := gitlab.Create(context.Background(), "fix2", "main", "title", "body")
	assert.NoError(t, err)
	assert.Equal(t, PR{Number: 4, HeadRef: "fix2", BaseRef: "main", State: "open", URL: "u4"}, pr)
	assert.NoError(t, gitlab.Update(context.Background(), 3, "t2", "d2"))
	assert.NoError(t, gitlab.Close(context.Background(), 3))

	assert.Equal(t, testToken, api.requests[0].header.Get("PRIVATE-TOKEN"))
	assert.Equal(t, path+"?state=opened&per_page=100&target_branch=main", api.requests[0].uri)
	assert.Equal(t, "fix2", api.requests[1].body["source_branch"])
	assert.Equal(t, "body", api.requests[1].body["description"])
	assert.Equal(t, map[string]any{"title": "t2", "description": "d2"}, api.requests[2].body)
	assert.Equal(t, map[string]any{"state_event": "close"}, api.requests[3].body)
}

func TestAzureDevOpsListCreateUpdateClose(t *testing.T) {
	api := newFakeAPI(t)
	const path = "/My%20Project/_apis/git/repositories/web/pullrequests"
	api.on(http.MethodGet, path, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("$skip") == "100" {
			jsonResponse(200, `{"value":[{"pullRequestId":9,"sourceRefName":"refs/heads/fix","targetRefName":"refs/heads/main","status":"active","forkSource":{"name":"refs/heads/fix"}}]}`)(w, r)

			return
		}
		page := make([]string, 0, 100)
		for i := 0; i < 100; i++ {
			page = append(page, `{"pullRequestId":3,"sourceRefName":"refs/heads/fix","targetRefName":"refs/heads/main","title":"t","description":"d","status":"active","repository":{"webUrl":"https://dev.azure.com/org/p/_git/web"}}`)
		}
		jsonResponse(200, `{"value":[`+strings.Join(page, ",")+`]}`)(w, r)
	})
	api.on(http.MethodPost, path, jsonResponse(201, `{"pullRequestId":4,"sourceRefName":"refs/heads/fix2","targetRefName":"refs/heads/main","status":"active"}`))
	api.on(http.MethodPatch, path+"/3", jsonResponse(200, `{}`))
	azure := NewAzureDevOps(api.server.URL, "My Project/web", testToken)

	prs, err := azure.ListOpen(context.Background(), "main")
	assert.NoError(t, err)
	assert.Len(t, prs, 100, "the pull request from a fork is left out")
	assert.Equal(t, PR{Number: 3, HeadRef: "fix", BaseRef: "main", Title: "t", Body: "d", State: "open", URL: "https://dev.azure.com/org/p/_git/web/pullrequest/3"}, prs[0])
	pr, err := azure.Create(context.Background(), "fix2", "main", "title", "body")
	assert.NoError(t, err)
	assert.Equal(t, PR{Number: 4, HeadRef: "fix2", BaseRef: "main", State: "open"}, pr)
	assert.NoError(t, azure.Update(context.Background(), 3, "t2", "d2"))
	assert.NoError(t, azure.Close(context.Background(), 3))

	user, password, ok := (&http.Request{Header: api.requests[0].header}).BasicAuth()
	assert.True(t, ok)
	assert.Equal(t, "", user)
	assert.Equal(t, testToken, password)
	query := api.requests[0]
	assert.Contains(t, query.uri, "searchCriteria.targetRefName=refs%2Fheads%2Fmain")
	assert.Contains(t, query.uri, "searchCriteria.status=active")
	assert.Contains(t, query.uri, "api-version=7.1")
	assert.Len(t, api.requests, 5, "a short page ends the listing")
	assert.Equal(t, map[string]any{"sourceRefName": "refs/heads/fix2", "targetRefName": "refs/heads/main", "title": "title", "description": "body"}, api.requests[2].body)
	assert.Equal(t, map[string]any{"title": "t2", "description": "d2"}, api.requests[3].body)
	assert.Equal(t, path+"/3?api-version=7.1", api.requests[3].uri)
	assert.Equal(t, map[string]any{"status": "abandoned"}, api.requests[4].body)
}

func TestAzureDevOpsFitBody(t *testing.T) {
	azure := NewAzureDevOps("u", "p/r", "t")

	assert.Equal(t, "short", azure.FitBody("short"))
	fitted := []rune(azure.FitBody(strings.Repeat("é", 5000)))
	assert.Len(t, fitted, azureMaxDescriptionLength)
	assert.Equal(t, '…', fitted[len(fitted)-1])
}

func TestRejectedTokenWith203IsAnError(t *testing.T) {
	api := newFakeAPI(t)
	api.on(http.MethodPatch, "/p/_apis/git/repositories/r/pullrequests/1", jsonResponse(203, `<html>Sign in</html>`))

	err := NewAzureDevOps(api.server.URL, "p/r", testToken).Close(context.Background(), 1)

	assert.ErrorIs(t, err, ErrRequest)
	assert.ErrorContains(t, err, "status code 203")
}

func TestBitbucketListCreateUpdateClose(t *testing.T) {
	api := newFakeAPI(t)
	const path = "/repositories/team/web/pullrequests"
	api.on(http.MethodGet, path, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			jsonResponse(200, `{"values":[`+
				`{"id":2,"source":{"branch":{"name":"b"},"repository":{"full_name":"team/web"}},"destination":{"branch":{"name":"main"},"repository":{"full_name":"team/web"}},"state":"OPEN"},`+
				`{"id":3,"source":{"branch":{"name":"b"},"repository":{"full_name":"fork/web"}},"destination":{"branch":{"name":"main"},"repository":{"full_name":"team/web"}},"state":"OPEN"}`+
				`]}`)(w, r)

			return
		}
		jsonResponse(200, `{"next":"`+api.server.URL+path+`?page=2","values":[{"id":1,"title":"t","summary":{"raw":"b"},"source":{"branch":{"name":"a"}},"destination":{"branch":{"name":"main"}},"state":"OPEN","links":{"html":{"href":"u1"}}}]}`)(w, r)
	})
	api.on(http.MethodPost, path, jsonResponse(201, `{"id":7,"source":{"branch":{"name":"fix"}},"destination":{"branch":{"name":"main"}},"state":"OPEN","links":{"html":{"href":"u7"}}}`))
	api.on(http.MethodPut, path+"/1", jsonResponse(200, `{}`))
	api.on(http.MethodPost, path+"/1/decline", jsonResponse(200, `{}`))
	bitbucket := NewBitbucket(api.server.URL, "team/web", testToken)

	prs, err := bitbucket.ListOpen(context.Background(), "main")
	assert.NoError(t, err)
	assert.Equal(t, []PR{
		{Number: 1, HeadRef: "a", BaseRef: "main", Title: "t", Body: "b", State: "open", URL: "u1"},
		{Number: 2, HeadRef: "b", BaseRef: "main", State: "open"},
	}, prs)
	pr, err := bitbucket.Create(context.Background(), "fix", "main", "title", "body")
	assert.NoError(t, err)
	assert.Equal(t, "u7", pr.URL)
	assert.NoError(t, bitbucket.Update(context.Background(), 1, "t2", "d2"))
	assert.NoError(t, bitbucket.Close(context.Background(), 1))

	assert.Equal(t, "Bearer "+testToken, api.requests[0].header.Get("Authorization"))
	assert.Contains(t, api.requests[0].uri, "q=destination.branch.name%3D%22main%22")
	assert.Equal(t, map[string]any{
		"title":               "title",
		"description":         "body",
		"source":              map[string]any{"branch": map[string]any{"name": "fix"}},
		"destination":         map[string]any{"branch": map[string]any{"name": "main"}},
		"close_source_branch": true,
	}, api.requests[2].body)
	assert.Equal(t, map[string]any{"title": "t2", "description": "d2"}, api.requests[3].body)
	assert.Equal(t, path+"/1/decline", api.requests[4].uri)
}

func TestBitbucketServerListCreateUpdateClose(t *testing.T) {
	api := newFakeAPI(t)
	const path = "/projects/PROJ/repos/web/pull-requests"
	api.on(http.MethodGet, path, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("start") == "25" {
			jsonResponse(200, `{"isLastPage":true,"values":[`+
				`{"id":2,"fromRef":{"id":"refs/heads/b","repository":{"slug":"web","project":{"key":"PROJ"}}},"toRef":{"id":"refs/heads/main","repository":{"slug":"web","project":{"key":"PROJ"}}},"state":"OPEN"},`+
				`{"id":3,"fromRef":{"id":"refs/heads/b","repository":{"slug":"web","project":{"key":"~ALICE"}}},"toRef":{"id":"refs/heads/main","repository":{"slug":"web","project":{"key":"PROJ"}}},"state":"OPEN"}`+
				`]}`)(w, r)

			return
		}
		jsonResponse(200, `{"isLastPage":false,"nextPageStart":25,"values":[{"id":1,"title":"t","description":"d","fromRef":{"id":"refs/heads/a"},"toRef":{"id":"refs/heads/main"},"state":"OPEN","links":{"self":[{"href":"u1"}]}}]}`)(w, r)
	})
	api.on(http.MethodPost, path, jsonResponse(201, `{"id":7,"fromRef":{"id":"refs/heads/fix"},"toRef":{"id":"refs/heads/main"},"state":"OPEN","links":{"self":[{"href":"u7"}]}}`))
	api.on(http.MethodGet, path+"/1", jsonResponse(200, `{"id":1,"version":4,"reviewers":[{"user":{"name":"alice"}}]}`))
	api.on(http.MethodPut, path+"/1", jsonResponse(200, `{}`))
	api.on(http.MethodPost, path+"/1/decline", jsonResponse(200, `{}`))
	server := NewBitbucketServer(api.server.URL, "PROJ/web", testToken)

	prs, err := server.ListOpen(context.Background(), "main")
	assert.NoError(t, err)
	assert.Equal(t, []PR{
		{Number: 1, HeadRef: "a", BaseRef: "main", Title: "t", Body: "d", State: "open", URL: "u1"},
		{Number: 2, HeadRef: "b", BaseRef: "main", State: "open"},
	}, prs)
	pr, err := server.Create(context.Background(), "fix", "main", "title", "body")
	assert.NoError(t, err)
	assert.Equal(t, PR{Number: 7, HeadRef: "fix", BaseRef: "main", State: "open", URL: "u7"}, pr)
	assert.NoError(t, server.Update(context.Background(), 1, "t2", "d2"))
	assert.NoError(t, server.Close(context.Background(), 1))

	assert.Equal(t, "Bearer "+testToken, api.requests[0].header.Get("Authorization"))
	assert.Equal(t, "no-check", api.requests[0].header.Get("X-Atlassian-Token"))
	assert.Contains(t, api.requests[0].uri, "at=refs%2Fheads%2Fmain")
	assert.Contains(t, api.requests[0].uri, "state=OPEN")
	repository := map[string]any{"slug": "web", "project": map[string]any{"key": "PROJ"}}
	assert.Equal(t, map[string]any{
		"title":       "title",
		"description": "body",
		"fromRef":     map[string]any{"id": "refs/heads/fix", "repository": repository},
		"toRef":       map[string]any{"id": "refs/heads/main", "repository": repository},
	}, api.requests[2].body)
	assert.Equal(t, map[string]any{
		"title":       "t2",
		"description": "d2",
		"version":     float64(4),
		"reviewers":   []any{map[string]any{"user": map[string]any{"name": "alice"}}},
	}, api.requests[4].body)
	assert.Equal(t, path+"/1/decline?version=4", api.requests[6].uri)
	assert.Equal(t, map[string]any{"version": float64(4)}, api.requests[6].body)
}

func TestErrorsNeverContainTheToken(t *testing.T) {
	api := newFakeAPI(t)
	api.on(http.MethodPost, "/repos/org/web/pulls", jsonResponse(422, `{"message":"bad token `+testToken+`"}`))

	_, err := NewGitHub(api.server.URL, "org/web", testToken).Create(context.Background(), "a", "b", "c", "d")

	assert.ErrorIs(t, err, ErrRequest)
	assert.ErrorContains(t, err, "status code 422")
	assert.NotContains(t, err.Error(), testToken)
	assert.Contains(t, err.Error(), redacted)
}

func TestGitAuthHeader(t *testing.T) {
	// base64("x-access-token:t") and base64("oauth2:t")
	assert.Equal(t, "Authorization: Basic eC1hY2Nlc3MtdG9rZW46dA==", NewGitHub("u", "o/r", "t").GitAuthHeader())
	assert.Equal(t, "Authorization: Basic b2F1dGgyOnQ=", NewGitLab("u", "o/r", "t").GitAuthHeader())
	// base64(":t") and base64("x-token-auth:t")
	assert.Equal(t, "Authorization: Basic OnQ=", NewAzureDevOps("u", "p/r", "t").GitAuthHeader())
	assert.Equal(t, "Authorization: Basic eC10b2tlbi1hdXRoOnQ=", NewBitbucket("u", "w/r", "t").GitAuthHeader())
	assert.Equal(t, "Authorization: Bearer t", NewBitbucketServer("u", "P/r", "t").GitAuthHeader())
	assert.Equal(t, "", NewGitHub("u", "o/r", "").GitAuthHeader())
	assert.Equal(t, "", NewBitbucketServer("u", "P/r", "").GitAuthHeader())
}

func TestRedact(t *testing.T) {
	assert.Equal(t, "a <redacted> b <redacted>", Redact("a x b y", "x", "y", ""))
	assert.False(t, strings.Contains(Redact(testToken, testToken), testToken))
}
