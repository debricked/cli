package provider

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const GitHubName = "github"

// GitHub works with github.com and GitHub Enterprise Server.
type GitHub struct {
	client apiClient
	// repository is "owner/name".
	repository string
}

// NewGitHub creates a GitHub provider. apiURL is https://api.github.com, or https://host/api/v3
// for GitHub Enterprise Server.
func NewGitHub(apiURL string, repository string, token string) *GitHub {
	return &GitHub{
		client: newAPIClient(apiURL, token, func(request *http.Request) {
			request.Header.Set("Authorization", "Bearer "+token)
			request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		}),
		repository: repository,
	}
}

func (g *GitHub) Name() string {
	return GitHubName
}

type gitHubRef struct {
	Ref  string `json:"ref"`
	Repo *struct {
		FullName string `json:"full_name"`
	} `json:"repo"`
}

// fromFork is also true if the head repository was deleted.
func (p gitHubPull) fromFork() bool {
	return p.Head.Repo == nil || p.Base.Repo == nil || !strings.EqualFold(p.Head.Repo.FullName, p.Base.Repo.FullName)
}

type gitHubPull struct {
	Number  int       `json:"number"`
	Head    gitHubRef `json:"head"`
	Base    gitHubRef `json:"base"`
	Title   string    `json:"title"`
	Body    string    `json:"body"`
	State   string    `json:"state"`
	HTMLURL string    `json:"html_url"`
}

func (p gitHubPull) toPR() PR {
	return PR{
		Number:  p.Number,
		HeadRef: p.Head.Ref,
		BaseRef: p.Base.Ref,
		Title:   p.Title,
		Body:    p.Body,
		State:   p.State,
		URL:     p.HTMLURL,
	}
}

func (g *GitHub) pullsURI() string {
	return "/repos/" + g.repository + "/pulls"
}

func (g *GitHub) ListOpen(ctx context.Context, base string) ([]PR, error) {
	uri := g.pullsURI() + "?state=open&per_page=100&base=" + url.QueryEscape(base)
	prs := []PR{}
	for uri != "" {
		var page []gitHubPull
		header, err := g.client.do(ctx, http.MethodGet, uri, nil, &page)
		if err != nil {
			return nil, err
		}
		for _, pull := range page {
			if !pull.fromFork() {
				prs = append(prs, pull.toPR())
			}
		}
		uri = nextLink(header)
	}

	return prs, nil
}

func (g *GitHub) Create(ctx context.Context, head string, base string, title string, body string) (PR, error) {
	var pull gitHubPull
	_, err := g.client.do(ctx, http.MethodPost, g.pullsURI(), map[string]string{
		"head":  head,
		"base":  base,
		"title": title,
		"body":  body,
	}, &pull)

	return pull.toPR(), err
}

func (g *GitHub) Update(ctx context.Context, number int, title string, body string) error {
	_, err := g.client.do(ctx, http.MethodPatch, fmt.Sprintf("%s/%d", g.pullsURI(), number), map[string]string{
		"title": title,
		"body":  body,
	}, nil)

	return err
}

func (g *GitHub) Close(ctx context.Context, number int) error {
	_, err := g.client.do(ctx, http.MethodPatch, fmt.Sprintf("%s/%d", g.pullsURI(), number), map[string]string{
		"state": "closed",
	}, nil)

	return err
}

func (g *GitHub) Token() string {
	return g.client.token
}

func (g *GitHub) GitAuthHeader() string {
	return basicAuthHeader("x-access-token", g.client.token)
}

var nextLinkRegex = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// nextLink reads the next page's URL from a Link header, or "" on the last page.
func nextLink(header http.Header) string {
	matches := nextLinkRegex.FindStringSubmatch(header.Get("Link"))
	if len(matches) < 2 {
		return ""
	}

	return matches[1]
}

func basicAuthHeader(user string, token string) string {
	if token == "" {
		return ""
	}

	return "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+token))
}
