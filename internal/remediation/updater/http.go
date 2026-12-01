package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"time"

	"github.com/debricked/cli/internal/client"
)

// The endpoints are provisional until the remediation service's contract is agreed.
const (
	UploadUri = "/api/1.0/open/remediation/files"
	// UpdateUri starts an update job. The service can take a while to update the files, so it
	// answers with a job ID, and the result is polled from ResultUri.
	UpdateUri = "/api/1.0/open/remediation/files/update"
	ResultUri = "/api/1.0/open/remediation/files/update/result"
)

// Job statuses reported by ResultUri.
const (
	JobQueued     = "queued"
	JobProcessing = "processing"
	JobCompleted  = "completed"
	JobFailed     = "failed"
)

const (
	maxErrorBodyLength  = 300
	DefaultPollInterval = 2 * time.Second
)

var ErrUpdateTimeout = errors.New("timed out waiting for the remediation service to update the files")

type uploadResponse struct {
	FileID string `json:"fileId"`
}

// updateResponse is the answer to UpdateUri: a job ID to poll, or the files if the service
// finished right away.
type updateResponse struct {
	JobID string        `json:"jobId"`
	Files []UpdatedFile `json:"files"`
}

type resultResponse struct {
	Status   string        `json:"status"`
	Progress int           `json:"progress"`
	Files    []UpdatedFile `json:"files"`
	Error    string        `json:"error"`
}

// HTTPUpdater talks to the remediation service through the Debricked API client, which handles
// authentication and retries.
type HTTPUpdater struct {
	DebClient client.IDebClient
	// PollInterval is the time between two result requests. Zero means DefaultPollInterval.
	PollInterval time.Duration
}

func (u HTTPUpdater) Upload(ctx context.Context, file File) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	fileData, err := writer.CreateFormFile("fileData", path.Base(file.Path))
	if err != nil {
		return "", err
	}
	if _, err = fileData.Write(file.Content); err != nil {
		return "", err
	}
	_ = writer.WriteField("fileRelativePath", file.Path)
	_ = writer.WriteField("repositoryName", file.Repository)
	_ = writer.WriteField("commitName", file.Commit)
	if err = writer.Close(); err != nil {
		return "", err
	}

	content, err := u.post(UploadUri, writer.FormDataContentType(), body)
	if err != nil {
		return "", fmt.Errorf("failed to upload %s. %w", file.Path, err)
	}

	var response uploadResponse
	if err = json.Unmarshal(content, &response); err != nil || response.FileID == "" {
		return "", fmt.Errorf("failed to upload %s. %w. The response has no file ID", file.Path, ErrUpdateFailed)
	}

	return response.FileID, nil
}

// Update starts an update job and waits for its result. It stops waiting when ctx is done.
func (u HTTPUpdater) Update(ctx context.Context, request UpdateRequest) ([]UpdatedFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	body, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}

	content, err := u.post(UpdateUri, "application/json", bytes.NewBuffer(body))
	if err != nil {
		return nil, err
	}

	var response updateResponse
	if err = json.Unmarshal(content, &response); err != nil {
		return nil, fmt.Errorf("%w. Malformed response. %s", ErrUpdateFailed, err)
	}
	if response.JobID == "" {
		// The service finished right away.
		return response.Files, nil
	}

	return u.waitForResult(ctx, response.JobID)
}

// waitForResult polls the result of an update job until it completes or fails.
func (u HTTPUpdater) waitForResult(ctx context.Context, jobID string) ([]UpdatedFile, error) {
	interval := u.PollInterval
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	uri := ResultUri + "?jobId=" + url.QueryEscape(jobID)

	for {
		if err := ctx.Err(); err != nil {
			return nil, waitError(err, jobID)
		}

		result, statusCode, err := u.getResult(uri)
		if err != nil {
			return nil, err
		}

		switch {
		case statusCode == http.StatusAccepted, result.Status == JobQueued, result.Status == JobProcessing:
			// Still running.
		case result.Status == JobCompleted:
			return result.Files, nil
		case result.Status == JobFailed:
			reason := result.Error
			if reason == "" {
				reason = "no reason given"
			}

			return nil, fmt.Errorf("%w. Job %s failed: %s", ErrUpdateFailed, jobID, truncate(reason, maxErrorBodyLength))
		default:
			return nil, fmt.Errorf("%w. Job %s has an unknown status %q", ErrUpdateFailed, jobID, result.Status)
		}

		select {
		case <-ctx.Done():
			return nil, waitError(ctx.Err(), jobID)
		case <-time.After(interval):
		}
	}
}

func (u HTTPUpdater) getResult(uri string) (resultResponse, int, error) {
	res, err := u.DebClient.Get(uri, "application/json")
	if err != nil {
		return resultResponse{}, 0, fmt.Errorf("%w. %s", ErrUpdateFailed, err)
	}
	content, err := readResponse(res)
	if err != nil {
		return resultResponse{}, 0, err
	}

	var result resultResponse
	if res.StatusCode == http.StatusAccepted && len(bytes.TrimSpace(content)) == 0 {
		return result, res.StatusCode, nil
	}
	if err = json.Unmarshal(content, &result); err != nil {
		return resultResponse{}, 0, fmt.Errorf("%w. Malformed result. %s", ErrUpdateFailed, err)
	}

	return result, res.StatusCode, nil
}

func waitError(err error, jobID string) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w (job %s). Increase the wait with --timeout", ErrUpdateTimeout, jobID)
	}

	return err
}

func (u HTTPUpdater) post(uri string, contentType string, body *bytes.Buffer) ([]byte, error) {
	res, err := u.DebClient.Post(uri, contentType, body, 0)
	if err != nil {
		return nil, fmt.Errorf("%w. %s", ErrUpdateFailed, err)
	}

	return readResponse(res)
}

// readResponse reads the body and fails on any status other than 200, 201 or 202.
func readResponse(res *http.Response) ([]byte, error) {
	defer func() { _ = res.Body.Close() }()

	content, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, fmt.Errorf("%w. %s", ErrUpdateFailed, err)
	}
	switch res.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusAccepted:
		return content, nil
	}

	return nil, fmt.Errorf(
		"%w. Status code: %d. %s",
		ErrUpdateFailed,
		res.StatusCode,
		truncate(string(content), maxErrorBodyLength),
	)
}

func truncate(value string, length int) string {
	if len(value) <= length {
		return value
	}

	return value[:length] + "…"
}
