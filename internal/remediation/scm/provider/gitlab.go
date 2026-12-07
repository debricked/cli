package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

const GitLabName = "gitlab"

// GitLab works with gitlab.com and self-managed GitLab. Its pull requests are merge requests.
type GitLab struct {
	client apiClient
	// project is the URL-encoded project path, e.g. group%2Fsubgroup%2Fname.
	project string
}

// NewGitLab creates a GitLab provider. apiURL is https://gitlab.com/api/v4 or https://host/api/v4,
// and repository the project path, e.g. group/subgroup/name.
func NewGitLab(apiURL string, repository string, token string) *GitLab {
	return &GitLab{
		client: newAPIClient(apiURL, token, func(request *http.Request) {
			request.Header.Set("PRIVATE-TOKEN", token)
		}),
		project: url.PathEscape(repository),
	}
}

func (g *GitLab) Name() string {
	return GitLabName
}

type gitLabMergeRequest struct {
	IID             int    `json:"iid"`
	SourceProjectID int    `json:"source_project_id"`
	TargetProjectID int    `json:"target_project_id"`
	SourceBranch    string `json:"source_branch"`
	TargetBranch    string `json:"target_branch"`
	Title           string `json:"title"`
	Description     string `json:"description"`
	State           string `json:"state"`
	WebURL          string `json:"web_url"`
}

func (m gitLabMergeRequest) toPR() PR {
	state := m.State
	if state == "opened" {
		state = "open"
	}

	return PR{
		Number:  m.IID,
		HeadRef: m.SourceBranch,
		BaseRef: m.TargetBranch,
		Title:   m.Title,
		Body:    m.Description,
		State:   state,
		URL:     m.WebURL,
	}
}

func (g *GitLab) mergeRequestsURI() string {
	return "/projects/" + g.project + "/merge_requests"
}

func (g *GitLab) ListOpen(ctx context.Context, base string) ([]PR, error) {
	uri := g.mergeRequestsURI() + "?state=opened&per_page=100&target_branch=" + url.QueryEscape(base)
	prs := []PR{}
	for page := 1; uri != ""; page++ {
		var mergeRequests []gitLabMergeRequest
		header, err := g.client.do(ctx, http.MethodGet, uri, nil, &mergeRequests)
		if err != nil {
			return nil, err
		}
		for _, mergeRequest := range mergeRequests {
			if mergeRequest.SourceProjectID == mergeRequest.TargetProjectID {
				prs = append(prs, mergeRequest.toPR())
			}
		}
		uri = nextLink(header)
		if uri == "" && header.Get("X-Next-Page") != "" {
			uri = g.mergeRequestsURI() + "?state=opened&per_page=100&target_branch=" + url.QueryEscape(base) +
				"&page=" + strconv.Itoa(page+1)
		}
	}

	return prs, nil
}

func (g *GitLab) Create(ctx context.Context, head string, base string, title string, body string) (PR, error) {
	var mergeRequest gitLabMergeRequest
	_, err := g.client.do(ctx, http.MethodPost, g.mergeRequestsURI(), map[string]any{
		"source_branch":        head,
		"target_branch":        base,
		"title":                title,
		"description":          body,
		"remove_source_branch": true,
	}, &mergeRequest)

	return mergeRequest.toPR(), err
}

func (g *GitLab) Update(ctx context.Context, number int, title string, body string) error {
	_, err := g.client.do(ctx, http.MethodPut, fmt.Sprintf("%s/%d", g.mergeRequestsURI(), number), map[string]string{
		"title":       title,
		"description": body,
	}, nil)

	return err
}

func (g *GitLab) Close(ctx context.Context, number int) error {
	_, err := g.client.do(ctx, http.MethodPut, fmt.Sprintf("%s/%d", g.mergeRequestsURI(), number), map[string]string{
		"state_event": "close",
	}, nil)

	return err
}

func (g *GitLab) Token() string {
	return g.client.token
}

func (g *GitLab) GitAuthHeader() string {
	return basicAuthHeader("oauth2", g.client.token)
}
