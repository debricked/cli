package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const (
	BitbucketName       = "bitbucket"
	bitbucketAPIURL     = "https://api.bitbucket.org/2.0"
	bitbucketPageLength = "50"
)

// Bitbucket works with Bitbucket Cloud. It authenticates with a repository, project or workspace
// access token.
type Bitbucket struct {
	client apiClient
	// pullRequestsURI is /repositories/{workspace}/{slug}/pullrequests, URL-encoded.
	pullRequestsURI string
}

// NewBitbucket creates a Bitbucket Cloud provider. apiURL is https://api.bitbucket.org/2.0, and
// repository "workspace/slug".
func NewBitbucket(apiURL string, repository string, token string) *Bitbucket {
	workspace, slug, _ := strings.Cut(repository, "/")

	return &Bitbucket{
		client: newAPIClient(apiURL, token, func(request *http.Request) {
			request.Header.Set("Authorization", "Bearer "+token)
		}),
		pullRequestsURI: "/repositories/" + url.PathEscape(workspace) + "/" + url.PathEscape(slug) + "/pullrequests",
	}
}

func (b *Bitbucket) Name() string {
	return BitbucketName
}

type bitbucketBranch struct {
	Branch struct {
		Name string `json:"name"`
	} `json:"branch"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

type bitbucketPullRequest struct {
	ID          int    `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Summary     struct {
		Raw string `json:"raw"`
	} `json:"summary"`
	State       string          `json:"state"`
	Source      bitbucketBranch `json:"source"`
	Destination bitbucketBranch `json:"destination"`
	Links       struct {
		HTML struct {
			Href string `json:"href"`
		} `json:"html"`
	} `json:"links"`
}

func (p bitbucketPullRequest) toPR() PR {
	state := "closed"
	if p.State == "OPEN" {
		state = "open"
	}

	return PR{
		Number:  p.ID,
		HeadRef: p.Source.Branch.Name,
		BaseRef: p.Destination.Branch.Name,
		Title:   p.Title,
		Body:    firstSet(p.Summary.Raw, p.Description),
		State:   state,
		URL:     p.Links.HTML.Href,
	}
}

func branchRef(name string) map[string]any {
	return map[string]any{"branch": map[string]string{"name": name}}
}

func (b *Bitbucket) ListOpen(ctx context.Context, base string) ([]PR, error) {
	query := url.Values{
		"state":   {"OPEN"},
		"pagelen": {bitbucketPageLength},
		"q":       {`destination.branch.name="` + strings.ReplaceAll(base, `"`, `\"`) + `"`},
	}
	uri := b.pullRequestsURI + "?" + query.Encode()
	prs := []PR{}
	for uri != "" {
		var page struct {
			Values []bitbucketPullRequest `json:"values"`
			Next   string                 `json:"next"`
		}
		if _, err := b.client.do(ctx, http.MethodGet, uri, nil, &page); err != nil {
			return nil, err
		}
		for _, pullRequest := range page.Values {
			if strings.EqualFold(pullRequest.Source.Repository.FullName, pullRequest.Destination.Repository.FullName) {
				prs = append(prs, pullRequest.toPR())
			}
		}
		uri = page.Next
	}

	return prs, nil
}

func (b *Bitbucket) Create(ctx context.Context, head string, base string, title string, body string) (PR, error) {
	var pullRequest bitbucketPullRequest
	_, err := b.client.do(ctx, http.MethodPost, b.pullRequestsURI, map[string]any{
		"title":               title,
		"description":         body,
		"source":              branchRef(head),
		"destination":         branchRef(base),
		"close_source_branch": true,
	}, &pullRequest)

	return pullRequest.toPR(), err
}

func (b *Bitbucket) Update(ctx context.Context, number int, title string, body string) error {
	_, err := b.client.do(ctx, http.MethodPut, fmt.Sprintf("%s/%d", b.pullRequestsURI, number), map[string]string{
		"title":       title,
		"description": body,
	}, nil)

	return err
}

// Close declines the pull request.
func (b *Bitbucket) Close(ctx context.Context, number int) error {
	_, err := b.client.do(ctx, http.MethodPost, fmt.Sprintf("%s/%d/decline", b.pullRequestsURI, number), nil, nil)

	return err
}

func (b *Bitbucket) Token() string {
	return b.client.token
}

func (b *Bitbucket) GitAuthHeader() string {
	return basicAuthHeader("x-token-auth", b.client.token)
}
