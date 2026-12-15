package client

import (
	"bytes"
	"context"
	"io"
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

func TestPostOnceTimesOut(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		<-release // never answers in time
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	t.Setenv("DEBRICKED_URI", server.URL)
	defer func(timeout time.Duration) { PostOnceTimeout = timeout }(PostOnceTimeout)
	PostOnceTimeout = 50 * time.Millisecond

	started := time.Now()
	res, err := NewDebClient(nil, fastRetryClient()).PostOnce("/api/1.0/cli/v1/remediate", "application/json", bytes.NewBufferString("{}"))

	if res != nil {
		_ = res.Body.Close()
	}
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(started), 5*time.Second)
}

func TestPostOnceBodyIsReadableAfterReturning(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(20 * time.Millisecond) // the body arrives after the headers
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("DEBRICKED_URI", server.URL)

	res, err := NewDebClient(nil, fastRetryClient()).PostOnce("/api/1.0/cli/v1/remediate", "application/json", bytes.NewBufferString("{}"))

	require.NoError(t, err)
	content, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	assert.Equal(t, `{"success":true}`, string(content))
	assert.NoError(t, res.Body.Close())
}
