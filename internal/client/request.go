package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/fatih/color"
	"github.com/hashicorp/go-retryablehttp"
)

var NoResErr = errors.New("failed to get response. Check out the Debricked status page: https://status.debricked.com/")
var SupportedFormatsFallbackError = errors.New("get supported formats from the server. Using cached data instead")

// ErrForbidden is returned for a 403 response.
var ErrForbidden = errors.New(`Forbidden. You don't have the necessary access to perform this action. 
		Make sure your access token has proper access https://docs.debricked.com/product/administration/generate-access-token
		For enterprise users: Contact your Debricked company admin or repository admin to request proper access https://docs.debricked.com/product/administration/users/role-based-access-control-enterprise`)

// ErrUnauthorized is returned for a 401 response that re-authenticating did not resolve.
var ErrUnauthorized = errors.New(`Unauthorized. Specify access token. 
Read more on https://docs.debricked.com/product/administration/generate-access-token`)

func get(uri string, debClient *DebClient, retry bool, format string) (*http.Response, error) {
	request, err := newRequest("GET", *debClient.host+uri, debClient.jwtToken, format, nil)
	if err != nil {
		return nil, err
	}
	res, _ := debClient.httpClient.Do(request)
	req := func() (*http.Response, error) {
		return get(uri, debClient, false, format)
	}

	return interpret(res, req, debClient, retry)
}

func post(uri string, debClient *DebClient, contentType string, body *bytes.Buffer, retry bool) (*http.Response, error) {
	request, err := newRequest("POST", *debClient.host+uri, debClient.jwtToken, "application/json", body)
	if err != nil {
		return nil, err
	}
	request.Header.Add("Content-Type", contentType)

	res, err := debClient.httpClient.Do(request)
	if err != nil {
		return nil, err
	}
	req := func() (*http.Response, error) {
		return post(uri, debClient, contentType, body, false)
	}

	return interpret(res, req, debClient, retry)
}

// PostOnceTimeout bounds a PostOnce request, from sending it to reading the whole response.
var PostOnceTimeout = 10 * time.Minute

// postOnce is post without retries on server errors, which could repeat the request's side effect.
// A request rejected as unauthorized is still sent again once re-authenticated. The request gives
// up after PostOnceTimeout, so a backend that never answers cannot hang the CLI.
func postOnce(uri string, debClient *DebClient, contentType string, body *bytes.Buffer, retry bool) (*http.Response, error) {
	request, err := newRequest("POST", *debClient.host+uri, debClient.jwtToken, "application/json", body)
	if err != nil {
		return nil, err
	}
	request.Header.Add("Content-Type", contentType)
	ctx, cancel := context.WithTimeout(withoutRetry(request.Context()), PostOnceTimeout)
	request = request.WithContext(ctx)

	res, err := debClient.httpClient.Do(request)
	if err != nil {
		cancel()

		return nil, err
	}
	req := func() (*http.Response, error) {
		return postOnce(uri, debClient, contentType, body, false)
	}

	interpreted, err := interpret(res, req, debClient, retry)
	if err != nil || interpreted != res {
		// No response, or the one from the re-authenticated request, which has its own deadline.
		cancel()

		return interpreted, err
	}
	// The deadline must last until the caller has read the body, so it ends when the body is closed.
	interpreted.Body = cancelOnClose{ReadCloser: interpreted.Body, cancel: cancel}

	return interpreted, nil
}

// cancelOnClose releases a request's context when its response body is closed.
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c cancelOnClose) Close() error {
	defer c.cancel()

	return c.ReadCloser.Close()
}

func postWithTimeout(uri string, debClient *DebClient, contentType string, body *bytes.Buffer, retry bool, timeout int) (*http.Response, error) {
	request, err := newRequest("POST", *debClient.host+uri, debClient.jwtToken, "application/json", body)
	if err != nil {
		return nil, err
	}
	request.Header.Add("Content-Type", contentType)

	timeoutDuration := time.Duration(timeout) * time.Second
	ctx, cancel := context.WithTimeout(request.Context(), timeoutDuration)
	defer cancel()
	request = request.WithContext(ctx)

	res, err := debClient.httpClient.Do(request)
	if err != nil {
		return nil, err
	}
	req := func() (*http.Response, error) {
		return post(uri, debClient, contentType, body, false)
	}

	return interpret(res, req, debClient, retry)
}

// newRequest creates a new HTTP request with necessary headers added
func newRequest(method string, url string, jwtToken string, format string, body io.Reader) (*retryablehttp.Request, error) {
	req, err := retryablehttp.NewRequest(method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Add("Accept", format)
	req.Header.Add("Authorization", "Bearer "+jwtToken)

	return req, nil
}

// interpret a http response
func interpret(res *http.Response, request func() (*http.Response, error), debClient *DebClient, retry bool) (*http.Response, error) {
	if res == nil {
		return nil, NoResErr
	} else if res.StatusCode == http.StatusForbidden {
		return nil, ErrForbidden
	} else if res.StatusCode == http.StatusUnauthorized {
		if retry {
			// The response is replaced by the retried request's: release its connection.
			_, _ = io.Copy(io.Discard, res.Body)
			_ = res.Body.Close()
			err := debClient.authenticate()
			if err != nil {
				return nil, ErrUnauthorized
			}

			return request()
		}

		return nil, ErrUnauthorized
	}

	return res, nil
}

type errorMessage struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (debClient *DebClient) authenticate() error {
	if debClient.accessToken != nil { // To avoid segfault
		if len(*debClient.accessToken) != 0 {
			return debClient.authenticateExplicitToken()
		}
	}

	return debClient.authenticateCachedToken()
}

func (debClient *DebClient) authenticateCachedToken() error {
	token, err := debClient.authenticator.Token()
	if err == nil {
		debClient.jwtToken = token.AccessToken
	}

	return err
}

func (debClient *DebClient) authenticateExplicitToken() error {
	uri := "/api/login_refresh"

	data := map[string]string{"refresh_token": *debClient.accessToken}
	jsonData, _ := json.Marshal(data)
	res, reqErr := debClient.httpClient.Post(
		*debClient.host+uri,
		"application/json",
		bytes.NewBuffer(jsonData),
	)
	if reqErr != nil {
		return reqErr
	}

	if res != nil {
		defer func() { _ = res.Body.Close() }()
	}

	var tokenData map[string]string
	body, _ := io.ReadAll(res.Body)
	err := json.Unmarshal(body, &tokenData)
	if err != nil {
		var errMessage errorMessage
		_ = json.Unmarshal(body, &errMessage)

		return fmt.Errorf("%s %s\n", color.RedString("⨯"), errMessage.Message)
	}
	debClient.jwtToken = tokenData["token"]

	return nil
}
