// Package provider opens, updates and closes pull requests (merge requests on GitLab) through
// each SCM's REST API.
package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	maxErrorBodyLength = 300
	requestTimeout     = 30 * time.Second
	redacted           = "<redacted>"
)

var ErrRequest = errors.New("SCM API request failed")

// PR is an open or closed pull request.
type PR struct {
	Number  int
	HeadRef string
	BaseRef string
	Title   string
	Body    string
	// State is "open" or "closed".
	State string
	URL   string
}

type IProvider interface {
	// Name is the provider's name, e.g. github.
	Name() string
	// ListOpen lists the open pull requests into the base branch. Pull requests from forks are left
	// out, as a fork's branch can have the same name as the CLI's.
	ListOpen(ctx context.Context, base string) ([]PR, error)
	Create(ctx context.Context, head string, base string, title string, body string) (PR, error)
	Update(ctx context.Context, number int, title string, body string) error
	Close(ctx context.Context, number int) error
	// GitAuthHeader is the HTTP header git sends to push to the provider over HTTPS with the token,
	// or "" if there is no token.
	GitAuthHeader() string
	// Token is the token the provider was set up with, to remove from error messages.
	Token() string
}

// IBodyLimiter is implemented by providers that limit the length of a pull request body.
type IBodyLimiter interface {
	// FitBody shortens body to the longest one the provider accepts.
	FitBody(body string) string
}

// apiClient sends JSON requests to an SCM API. Error messages never contain the token.
type apiClient struct {
	httpClient *http.Client
	baseURL    string
	token      string
	authHeader func(request *http.Request)
}

func newAPIClient(baseURL string, token string, authHeader func(request *http.Request)) apiClient {
	return apiClient{
		httpClient: &http.Client{Timeout: requestTimeout},
		baseURL:    strings.TrimSuffix(baseURL, "/"),
		token:      token,
		authHeader: authHeader,
	}
}

// do sends the request and decodes a JSON response into out, if out is not nil. It returns the
// response headers, which hold the pagination links.
func (c apiClient) do(ctx context.Context, method string, uri string, in any, out any) (http.Header, error) {
	var body io.Reader
	if in != nil {
		encoded, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(encoded)
	}

	url := uri
	if !strings.HasPrefix(uri, "http://") && !strings.HasPrefix(uri, "https://") {
		url = c.baseURL + uri
	}
	request, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, c.redactError(err)
	}
	request.Header.Set("Accept", "application/json")
	if in != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		c.authHeader(request)
	}

	response, err := c.httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%w. %s %s: %s", ErrRequest, method, uri, c.redact(err.Error()))
	}
	defer func() { _ = response.Body.Close() }()

	content, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("%w. %s %s: %s", ErrRequest, method, uri, c.redact(err.Error()))
	}
	// Azure DevOps answers a rejected token with a 203 and a sign-in page.
	if response.StatusCode < 200 || response.StatusCode > 299 || response.StatusCode == http.StatusNonAuthoritativeInfo {
		return nil, fmt.Errorf(
			"%w. %s %s: status code %d. %s",
			ErrRequest,
			method,
			uri,
			response.StatusCode,
			truncate(c.redact(string(content)), maxErrorBodyLength),
		)
	}
	if out != nil {
		if err = json.Unmarshal(content, out); err != nil {
			return nil, fmt.Errorf("%w. %s %s: malformed response. %s", ErrRequest, method, uri, err)
		}
	}

	return response.Header, nil
}

func (c apiClient) redact(value string) string {
	return Redact(value, c.token)
}

func (c apiClient) redactError(err error) error {
	return errors.New(c.redact(err.Error()))
}

// Redact replaces every secret in value.
func Redact(value string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			value = strings.ReplaceAll(value, secret, redacted)
		}
	}

	return value
}

func truncate(value string, length int) string {
	if len(value) <= length {
		return value
	}

	return value[:length] + "…"
}
