package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	AzureDevOpsName           = "azure-devops"
	azureAPIVersion           = "7.1"
	azurePageSize             = 100
	azureMaxDescriptionLength = 4000
	refsHeads                 = "refs/heads/"
)

// AzureDevOps works with Azure DevOps Services and Azure DevOps Server.
type AzureDevOps struct {
	client apiClient
	// pullRequestsURI is /{project}/_apis/git/repositories/{name}/pullrequests, URL-encoded.
	pullRequestsURI string
}

// NewAzureDevOps creates an Azure DevOps provider. apiURL is the collection URL, e.g.
// https://dev.azure.com/org or https://host/tfs/DefaultCollection, and repository "project/name".
func NewAzureDevOps(apiURL string, repository string, token string) *AzureDevOps {
	project, name, _ := strings.Cut(repository, "/")

	return &AzureDevOps{
		// Basic auth with an empty user works for both personal access tokens and System.AccessToken.
		client: newAPIClient(apiURL, token, func(request *http.Request) {
			request.SetBasicAuth("", token)
		}),
		pullRequestsURI: "/" + url.PathEscape(project) + "/_apis/git/repositories/" + url.PathEscape(name) + "/pullrequests",
	}
}

func (a *AzureDevOps) Name() string {
	return AzureDevOpsName
}

type azurePullRequest struct {
	PullRequestID int    `json:"pullRequestId"`
	SourceRefName string `json:"sourceRefName"`
	TargetRefName string `json:"targetRefName"`
	Title         string `json:"title"`
	Description   string `json:"description"`
	Status        string `json:"status"`
	// ForkSource is set on pull requests from forks.
	ForkSource *struct{} `json:"forkSource"`
	Repository struct {
		WebURL string `json:"webUrl"`
	} `json:"repository"`
}

func (p azurePullRequest) toPR() PR {
	state := "closed"
	if p.Status == "active" {
		state = "open"
	}
	webURL := ""
	if p.Repository.WebURL != "" {
		webURL = fmt.Sprintf("%s/pullrequest/%d", p.Repository.WebURL, p.PullRequestID)
	}

	return PR{
		Number:  p.PullRequestID,
		HeadRef: strings.TrimPrefix(p.SourceRefName, refsHeads),
		BaseRef: strings.TrimPrefix(p.TargetRefName, refsHeads),
		Title:   p.Title,
		Body:    p.Description,
		State:   state,
		URL:     webURL,
	}
}

func (a *AzureDevOps) pullRequestURI(number int) string {
	return fmt.Sprintf("%s/%d?api-version=%s", a.pullRequestsURI, number, azureAPIVersion)
}

func (a *AzureDevOps) ListOpen(ctx context.Context, base string) ([]PR, error) {
	prs := []PR{}
	for skip := 0; ; skip += azurePageSize {
		query := url.Values{
			"searchCriteria.status":        {"active"},
			"searchCriteria.targetRefName": {refsHeads + base},
			"$top":                         {strconv.Itoa(azurePageSize)},
			"$skip":                        {strconv.Itoa(skip)},
			"api-version":                  {azureAPIVersion},
		}
		var page struct {
			Value []azurePullRequest `json:"value"`
		}
		if _, err := a.client.do(ctx, http.MethodGet, a.pullRequestsURI+"?"+query.Encode(), nil, &page); err != nil {
			return nil, err
		}
		for _, pullRequest := range page.Value {
			if pullRequest.ForkSource == nil {
				prs = append(prs, pullRequest.toPR())
			}
		}
		if len(page.Value) < azurePageSize {
			return prs, nil
		}
	}
}

func (a *AzureDevOps) Create(ctx context.Context, head string, base string, title string, body string) (PR, error) {
	var pullRequest azurePullRequest
	_, err := a.client.do(ctx, http.MethodPost, a.pullRequestsURI+"?api-version="+azureAPIVersion, map[string]string{
		"sourceRefName": refsHeads + head,
		"targetRefName": refsHeads + base,
		"title":         title,
		"description":   a.FitBody(body),
	}, &pullRequest)

	return pullRequest.toPR(), err
}

func (a *AzureDevOps) Update(ctx context.Context, number int, title string, body string) error {
	_, err := a.client.do(ctx, http.MethodPatch, a.pullRequestURI(number), map[string]string{
		"title":       title,
		"description": a.FitBody(body),
	}, nil)

	return err
}

// Close abandons the pull request.
func (a *AzureDevOps) Close(ctx context.Context, number int) error {
	_, err := a.client.do(ctx, http.MethodPatch, a.pullRequestURI(number), map[string]string{
		"status": "abandoned",
	}, nil)

	return err
}

func (a *AzureDevOps) Token() string {
	return a.client.token
}

func (a *AzureDevOps) GitAuthHeader() string {
	return basicAuthHeader("", a.client.token)
}

// FitBody shortens body to the 4000 characters Azure DevOps accepts in a description.
func (a *AzureDevOps) FitBody(body string) string {
	runes := []rune(body)
	if len(runes) <= azureMaxDescriptionLength {
		return body
	}

	return string(runes[:azureMaxDescriptionLength-1]) + "…"
}
