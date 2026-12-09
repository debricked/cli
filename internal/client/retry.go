package client

import (
	"context"
	"net/http"
	"time"

	"github.com/hashicorp/go-retryablehttp"
)

type noRetryKey struct{}

// withoutRetry marks a request context so that the request is sent once, even if it fails.
func withoutRetry(ctx context.Context) context.Context {
	return context.WithValue(ctx, noRetryKey{}, true)
}

func NewRetryClient() *retryablehttp.Client {
	client := retryablehttp.NewClient()
	client.RetryMax = 3
	client.RetryWaitMax = time.Second * 15
	client.RetryWaitMin = time.Second * 3
	client.Logger = nil
	client.CheckRetry = checkRetry

	return client
}

func checkRetry(ctx context.Context, res *http.Response, err error) (bool, error) {
	if ctx.Value(noRetryKey{}) != nil {
		return false, nil
	}

	return retryablehttp.DefaultRetryPolicy(ctx, res, err)
}
