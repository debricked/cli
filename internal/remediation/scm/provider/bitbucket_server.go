package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	BitbucketServerName     = "bitbucket-server"
	bitbucketServerPageSize = 100
)

// BitbucketServer works with Bitbucket Data Center and Server. It authenticates with an HTTP
// access token.
type BitbucketServer struct {
	client  apiClient
	project string
	slug    string
}

// NewBitbucketServer creates a Bitbucket Data Center provider. apiURL is
// https://host/rest/api/latest, and repository "PROJECT/slug".
func NewBitbucketServer(apiURL string, repository string, token string) *BitbucketServer {
	project, slug, _ := strings.Cut(repository, "/")

	return &BitbucketServer{
		client: newAPIClient(apiURL, token, func(request *http.Request) {
			request.Header.Set("Authorization", "Bearer "+token)
			// Skips the XSRF check Bitbucket applies to some POST requests.
			request.Header.Set("X-Atlassian-Token", "no-check")
		}),
		project: project,
		slug:    slug,
	}
}

func (b *BitbucketServer) Name() string {
	return BitbucketServerName
}

type bitbucketServerRef struct {
	ID         string `json:"id"`
	Repository struct {
		Slug    string `json:"slug"`
		Project struct {
			Key string `json:"key"`
		} `json:"project"`
	} `json:"repository"`
}

type bitbucketServerPullRequest struct {
	ID          int                `json:"id"`
	Version     int                `json:"version"`
	Title       string             `json:"title"`
	Description string             `json:"description"`
	State       string             `json:"state"`
	FromRef     bitbucketServerRef `json:"fromRef"`
	ToRef       bitbucketServerRef `json:"toRef"`
	Reviewers   json.RawMessage    `json:"reviewers"`
	Links       struct {
		Self []struct {
			Href string `json:"href"`
		} `json:"self"`
	} `json:"links"`
}

func (p bitbucketServerPullRequest) toPR() PR {
	state := "closed"
	if p.State == "OPEN" {
		state = "open"
	}
	webURL := ""
	if len(p.Links.Self) > 0 {
		webURL = p.Links.Self[0].Href
	}

	return PR{
		Number:  p.ID,
		HeadRef: strings.TrimPrefix(p.FromRef.ID, refsHeads),
		BaseRef: strings.TrimPrefix(p.ToRef.ID, refsHeads),
		Title:   p.Title,
		Body:    p.Description,
		State:   state,
		URL:     webURL,
	}
}

func (b *BitbucketServer) pullRequestsURI() string {
	return "/projects/" + url.PathEscape(b.project) + "/repos/" + url.PathEscape(b.slug) + "/pull-requests"
}

func (b *BitbucketServer) ref(branch string) map[string]any {
	return map[string]any{
		"id": refsHeads + branch,
		"repository": map[string]any{
			"slug":    b.slug,
			"project": map[string]string{"key": b.project},
		},
	}
}

func (b *BitbucketServer) ListOpen(ctx context.Context, base string) ([]PR, error) {
	prs := []PR{}
	for start := 0; ; {
		query := url.Values{
			"state":     {"OPEN"},
			"direction": {"INCOMING"},
			"at":        {refsHeads + base},
			"limit":     {strconv.Itoa(bitbucketServerPageSize)},
			"start":     {strconv.Itoa(start)},
		}
		var page struct {
			Values        []bitbucketServerPullRequest `json:"values"`
			IsLastPage    bool                         `json:"isLastPage"`
			NextPageStart int                          `json:"nextPageStart"`
		}
		if _, err := b.client.do(ctx, http.MethodGet, b.pullRequestsURI()+"?"+query.Encode(), nil, &page); err != nil {
			return nil, err
		}
		for _, pullRequest := range page.Values {
			if pullRequest.FromRef.Repository == pullRequest.ToRef.Repository {
				prs = append(prs, pullRequest.toPR())
			}
		}
		if page.IsLastPage || page.NextPageStart <= start {
			return prs, nil
		}
		start = page.NextPageStart
	}
}

func (b *BitbucketServer) Create(ctx context.Context, head string, base string, title string, body string) (PR, error) {
	var pullRequest bitbucketServerPullRequest
	_, err := b.client.do(ctx, http.MethodPost, b.pullRequestsURI(), map[string]any{
		"title":       title,
		"description": body,
		"fromRef":     b.ref(head),
		"toRef":       b.ref(base),
	}, &pullRequest)

	return pullRequest.toPR(), err
}

// get reads the pull request, whose version every change must name.
func (b *BitbucketServer) get(ctx context.Context, number int) (bitbucketServerPullRequest, error) {
	var pullRequest bitbucketServerPullRequest
	_, err := b.client.do(ctx, http.MethodGet, fmt.Sprintf("%s/%d", b.pullRequestsURI(), number), nil, &pullRequest)

	return pullRequest, err
}

func (b *BitbucketServer) Update(ctx context.Context, number int, title string, body string) error {
	pullRequest, err := b.get(ctx, number)
	if err != nil {
		return err
	}
	update := map[string]any{"title": title, "description": body, "version": pullRequest.Version}
	// Older versions remove the reviewers that are left out.
	if len(pullRequest.Reviewers) > 0 {
		update["reviewers"] = pullRequest.Reviewers
	}
	_, err = b.client.do(ctx, http.MethodPut, fmt.Sprintf("%s/%d", b.pullRequestsURI(), number), update, nil)

	return err
}

// Close declines the pull request.
func (b *BitbucketServer) Close(ctx context.Context, number int) error {
	pullRequest, err := b.get(ctx, number)
	if err != nil {
		return err
	}
	_, err = b.client.do(
		ctx,
		http.MethodPost,
		fmt.Sprintf("%s/%d/decline?version=%d", b.pullRequestsURI(), number, pullRequest.Version),
		map[string]int{"version": pullRequest.Version},
		nil,
	)

	return err
}

func (b *BitbucketServer) Token() string {
	return b.client.token
}

func (b *BitbucketServer) GitAuthHeader() string {
	if b.client.token == "" {
		return ""
	}

	return "Authorization: Bearer " + b.client.token
}
