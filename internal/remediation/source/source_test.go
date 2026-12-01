package source

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/debricked/cli/internal/client/testdata"
	"github.com/stretchr/testify/assert"
)

const responseJson = `{"recommendations": [
  {"vulnerabilityId": "1", "cve": "CVE-2024-0001", "ecosystem": "npm", "package": "lodash", "currentVersion": "4.17.20", "fixedVersion": "4.17.21", "direct": true},
  {"vulnerabilityId": "2", "cve": "CVE-2024-0002", "ecosystem": "golang", "package": "golang.org/x/net", "currentVersion": "0.1.0", "fixedVersion": "0.23.0"}
]}`

func TestFilter(t *testing.T) {
	recommendations := []Recommendation{
		{VulnerabilityID: "1", CVE: "CVE-1", Package: "a"},
		{VulnerabilityID: "2", CVE: "CVE-2", Package: "b"},
	}

	cases := map[string]struct {
		request  Request
		expected []string
	}{
		"no filter":            {Request{}, []string{"a", "b"}},
		"by vulnerability id":  {Request{Vulnerabilities: []string{"2"}}, []string{"b"}},
		"by cve":               {Request{Vulnerabilities: []string{"CVE-1"}}, []string{"a"}},
		"by package":           {Request{Packages: []string{"b"}}, []string{"b"}},
		"both filters, no hit": {Request{Vulnerabilities: []string{"1"}, Packages: []string{"b"}}, []string{}},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			names := []string{}
			for _, recommendation := range Filter(recommendations, c.request) {
				names = append(names, recommendation.Package)
			}
			assert.Equal(t, c.expected, names)
		})
	}
}

func TestFileSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recommendations.json")
	assert.NoError(t, os.WriteFile(path, []byte(responseJson), 0600))

	recommendations, err := FileSource{Path: path}.GetRecommendations(context.Background(), Request{Packages: []string{"lodash"}})

	assert.NoError(t, err)
	assert.Len(t, recommendations, 1)
	assert.Equal(t, "4.17.21", recommendations[0].FixedVersion)
	assert.True(t, recommendations[0].Direct)
}

func TestFileSourceMissingFile(t *testing.T) {
	_, err := FileSource{Path: filepath.Join(t.TempDir(), "missing.json")}.GetRecommendations(context.Background(), Request{})

	assert.ErrorIs(t, err, ErrSourceUnavailable)
}

func TestFileSourceMalformedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recommendations.json")
	assert.NoError(t, os.WriteFile(path, []byte("{"), 0600))

	_, err := FileSource{Path: path}.GetRecommendations(context.Background(), Request{})

	assert.ErrorIs(t, err, ErrSourceUnavailable)
}

func TestHTTPSource(t *testing.T) {
	debClient := testdata.NewDebClientMock()
	debClient.AddMockUriResponse(RecommendationsUri, testdata.MockResponse{
		StatusCode:   http.StatusOK,
		ResponseBody: io.NopCloser(strings.NewReader(responseJson)),
	})

	recommendations, err := HTTPSource{DebClient: debClient}.GetRecommendations(context.Background(), Request{Repository: "org/repo", Commit: "abc"})

	assert.NoError(t, err)
	assert.Len(t, recommendations, 2)
	assert.Equal(t, "golang.org/x/net", recommendations[1].Package)
}

func TestHTTPSourceErrorStatus(t *testing.T) {
	debClient := testdata.NewDebClientMock()
	debClient.AddMockUriResponse(RecommendationsUri, testdata.MockResponse{
		StatusCode:   http.StatusNotFound,
		ResponseBody: io.NopCloser(strings.NewReader(strings.Repeat("x", 1000))),
	})

	_, err := HTTPSource{DebClient: debClient}.GetRecommendations(context.Background(), Request{})

	assert.ErrorIs(t, err, ErrSourceUnavailable)
	assert.Contains(t, err.Error(), "404")
	assert.Less(t, len(err.Error()), 500, "the error body is truncated")
}

func TestHTTPSourceRequestError(t *testing.T) {
	debClient := testdata.NewDebClientMock()
	debClient.AddMockUriResponse(RecommendationsUri, testdata.MockResponse{Error: errors.New("offline")})

	_, err := HTTPSource{DebClient: debClient}.GetRecommendations(context.Background(), Request{})

	assert.ErrorIs(t, err, ErrSourceUnavailable)
	assert.Contains(t, err.Error(), "offline")
}

func TestHTTPSourceMalformedResponse(t *testing.T) {
	debClient := testdata.NewDebClientMock()
	debClient.AddMockUriResponse(RecommendationsUri, testdata.MockResponse{
		StatusCode:   http.StatusOK,
		ResponseBody: io.NopCloser(strings.NewReader("not json")),
	})

	_, err := HTTPSource{DebClient: debClient}.GetRecommendations(context.Background(), Request{})

	assert.ErrorIs(t, err, ErrSourceUnavailable)
}

func TestCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := HTTPSource{DebClient: testdata.NewDebClientMock()}.GetRecommendations(ctx, Request{})
	assert.ErrorIs(t, err, context.Canceled)

	_, err = FileSource{Path: "x"}.GetRecommendations(ctx, Request{})
	assert.ErrorIs(t, err, context.Canceled)
}
