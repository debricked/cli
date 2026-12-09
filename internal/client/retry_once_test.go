package client

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/go-retryablehttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failingServer answers every request with a 500 and counts them.
func failingServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	hits := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)

	return server, hits
}

func fastRetryClient() *retryablehttp.Client {
	retryClient := NewRetryClient()
	retryClient.RetryWaitMin = time.Millisecond
	retryClient.RetryWaitMax = time.Millisecond

	return retryClient
}

func TestRetryClientRetriesServerErrors(t *testing.T) {
	server, hits := failingServer(t)
	request, err := retryablehttp.NewRequest(http.MethodPost, server.URL, []byte("{}"))
	require.NoError(t, err)

	_, _ = fastRetryClient().Do(request) //nolint:bodyclose

	assert.Equal(t, int32(4), hits.Load())
}

func TestRetryClientSendsMarkedRequestsOnce(t *testing.T) {
	server, hits := failingServer(t)
	request, err := retryablehttp.NewRequestWithContext(withoutRetry(context.Background()), http.MethodPost, server.URL, []byte("{}"))
	require.NoError(t, err)

	res, err := fastRetryClient().Do(request)

	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	assert.Equal(t, http.StatusInternalServerError, res.StatusCode)
	assert.Equal(t, int32(1), hits.Load())
}

func TestPostOnceIsNotRetried(t *testing.T) {
	server, hits := failingServer(t)
	t.Setenv("DEBRICKED_URI", server.URL)
	debClient := NewDebClient(nil, fastRetryClient())

	res, err := debClient.PostOnce("/api/1.0/cli/v1/remediate", "application/json", bytes.NewBufferString("{}"))

	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	assert.Equal(t, http.StatusInternalServerError, res.StatusCode)
	assert.Equal(t, int32(1), hits.Load())
}
