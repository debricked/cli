package updater

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/debricked/cli/internal/client/testdata"
	"github.com/stretchr/testify/assert"
)

const packageJson = `{
  "name": "web",
  "dependencies": {
    "lodash": "^4.17.20",
    "@scope/pkg": "~1.0.0",
    "lodash-es": "4.17.20"
  },
  "devDependencies": {
    "minimist": ">=1.2.0"
  }
}
`

const packageLockV3 = `{
  "name": "web",
  "lockfileVersion": 3,
  "packages": {
    "": {
      "name": "web",
      "dependencies": {
        "lodash": "^4.17.20"
      }
    },
    "node_modules/lodash": {
      "version": "4.17.20",
      "resolved": "https://registry.npmjs.org/lodash/-/lodash-4.17.20.tgz"
    },
    "node_modules/a/node_modules/lodash": {
      "version": "4.17.19"
    },
    "node_modules/lodash-es": {
      "version": "4.17.20"
    }
  }
}
`

const packageLockV1 = `{
  "lockfileVersion": 1,
  "dependencies": {
    "lodash": {
      "version": "4.17.20",
      "resolved": "https://registry.npmjs.org/lodash/-/lodash-4.17.20.tgz"
    }
  }
}
`

func upload(t *testing.T, u *LocalUpdater, path, content string) string {
	t.Helper()
	id, err := u.Upload(context.Background(), File{Path: path, Content: []byte(content)})
	assert.NoError(t, err)

	return id
}

func TestLocalUpdaterPackageJson(t *testing.T) {
	u := NewLocalUpdater()
	id := upload(t, u, "web/package.json", packageJson)

	updated, err := u.Update(context.Background(), UpdateRequest{
		FileIDs:  []string{id},
		Packages: []Package{{Name: "lodash", Version: "4.17.21"}, {Name: "@scope/pkg", Version: "1.0.5"}, {Name: "minimist", Version: "1.2.6"}},
	})

	assert.NoError(t, err)
	assert.Len(t, updated, 1)
	assert.Equal(t, id, updated[0].FileID)
	assert.Equal(t, strings.NewReplacer(
		`"lodash": "^4.17.20"`, `"lodash": "^4.17.21"`,
		`"@scope/pkg": "~1.0.0"`, `"@scope/pkg": "~1.0.5"`,
		`"minimist": ">=1.2.0"`, `"minimist": ">=1.2.6"`,
	).Replace(packageJson), updated[0].Content, "only the versions change, lodash-es is untouched")
}

func TestLocalUpdaterPackageLockV3(t *testing.T) {
	u := NewLocalUpdater()
	id := upload(t, u, "package-lock.json", packageLockV3)

	updated, err := u.Update(context.Background(), UpdateRequest{FileIDs: []string{id}, Packages: []Package{{Name: "lodash", Version: "4.17.21"}}})

	assert.NoError(t, err)
	assert.Len(t, updated, 1)
	content := updated[0].Content
	assert.Contains(t, content, `"lodash": "^4.17.21"`)
	assert.Contains(t, content, "\"node_modules/lodash\": {\n      \"version\": \"4.17.21\"")
	assert.Contains(t, content, "\"node_modules/a/node_modules/lodash\": {\n      \"version\": \"4.17.21\"")
	assert.Contains(t, content, "\"node_modules/lodash-es\": {\n      \"version\": \"4.17.20\"")
}

func TestLocalUpdaterPackageLockV1(t *testing.T) {
	u := NewLocalUpdater()
	id := upload(t, u, "npm-shrinkwrap.json", packageLockV1)

	updated, err := u.Update(context.Background(), UpdateRequest{FileIDs: []string{id}, Packages: []Package{{Name: "lodash", Version: "4.17.21"}}})

	assert.NoError(t, err)
	assert.Contains(t, updated[0].Content, `"version": "4.17.21"`)
}

func TestLocalUpdaterLeavesOtherFilesAndUnchangedFilesOut(t *testing.T) {
	u := NewLocalUpdater()
	yarnID := upload(t, u, "yarn.lock", "lodash@^4.17.20:\n  version \"4.17.20\"\n")
	manifestID := upload(t, u, "package.json", packageJson)

	updated, err := u.Update(context.Background(), UpdateRequest{
		FileIDs:  []string{yarnID, manifestID},
		Packages: []Package{{Name: "not-a-dependency", Version: "1.0.0"}},
	})

	assert.NoError(t, err)
	assert.Empty(t, updated)
}

func TestLocalUpdaterUnknownID(t *testing.T) {
	_, err := NewLocalUpdater().Update(context.Background(), UpdateRequest{FileIDs: []string{"nope"}})

	assert.ErrorIs(t, err, ErrUpdateFailed)
}

func TestLocalUpdaterCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	u := NewLocalUpdater()

	_, err := u.Upload(ctx, File{})
	assert.ErrorIs(t, err, context.Canceled)
	_, err = u.Update(ctx, UpdateRequest{})
	assert.ErrorIs(t, err, context.Canceled)
}

func respond(status int, body string) testdata.MockResponse {
	return testdata.MockResponse{StatusCode: status, ResponseBody: io.NopCloser(strings.NewReader(body))}
}

func TestHTTPUpdaterUpload(t *testing.T) {
	debClient := testdata.NewDebClientMock()
	debClient.AddMockUriResponse(UploadUri, respond(http.StatusOK, `{"fileId":"abc"}`))

	id, err := HTTPUpdater{DebClient: debClient}.Upload(context.Background(), File{Path: "web/package.json", Content: []byte("{}")})

	assert.NoError(t, err)
	assert.Equal(t, "abc", id)
}

func TestHTTPUpdaterUploadWithoutID(t *testing.T) {
	debClient := testdata.NewDebClientMock()
	debClient.AddMockUriResponse(UploadUri, respond(http.StatusOK, `{}`))

	_, err := HTTPUpdater{DebClient: debClient}.Upload(context.Background(), File{Path: "package.json"})

	assert.ErrorIs(t, err, ErrUpdateFailed)
	assert.ErrorContains(t, err, "package.json")
}

func TestHTTPUpdaterUploadErrorStatus(t *testing.T) {
	debClient := testdata.NewDebClientMock()
	debClient.AddMockUriResponse(UploadUri, respond(http.StatusBadRequest, strings.Repeat("x", 1000)))

	_, err := HTTPUpdater{DebClient: debClient}.Upload(context.Background(), File{Path: "package.json"})

	assert.ErrorIs(t, err, ErrUpdateFailed)
	assert.ErrorContains(t, err, "400")
	assert.Less(t, len(err.Error()), 500, "the error body is truncated")
}

func newPollingUpdater(debClient *testdata.DebClientMock) HTTPUpdater {
	return HTTPUpdater{DebClient: debClient, PollInterval: time.Millisecond}
}

func TestHTTPUpdaterUpdateAnsweredRightAway(t *testing.T) {
	debClient := testdata.NewDebClientMock()
	debClient.AddMockUriResponse(UpdateUri, respond(http.StatusOK, `{"files":[{"fileId":"abc","content":"{\"a\":1}"}]}`))

	updated, err := newPollingUpdater(debClient).Update(context.Background(), UpdateRequest{FileIDs: []string{"abc"}})

	assert.NoError(t, err)
	assert.Equal(t, []UpdatedFile{{FileID: "abc", Content: `{"a":1}`}}, updated)
}

func TestHTTPUpdaterUpdatePollsResult(t *testing.T) {
	debClient := testdata.NewDebClientMock()
	debClient.AddMockUriResponse(UpdateUri, respond(http.StatusAccepted, `{"jobId":"job-1"}`))
	debClient.AddMockUriResponse(ResultUri, respond(http.StatusAccepted, ``))
	debClient.AddMockUriResponse(ResultUri, respond(http.StatusOK, `{"status":"queued"}`))
	debClient.AddMockUriResponse(ResultUri, respond(http.StatusOK, `{"status":"processing","progress":50}`))
	debClient.AddMockUriResponse(ResultUri, respond(http.StatusOK, `{"status":"completed","files":[{"fileId":"abc","content":"{}"}]}`))

	updated, err := newPollingUpdater(debClient).Update(context.Background(), UpdateRequest{FileIDs: []string{"abc"}})

	assert.NoError(t, err)
	assert.Equal(t, []UpdatedFile{{FileID: "abc", Content: "{}"}}, updated)
}

func TestHTTPUpdaterUpdateCompletedWithoutChanges(t *testing.T) {
	debClient := testdata.NewDebClientMock()
	debClient.AddMockUriResponse(UpdateUri, respond(http.StatusOK, `{"jobId":"job-1"}`))
	debClient.AddMockUriResponse(ResultUri, respond(http.StatusOK, `{"status":"completed"}`))

	updated, err := newPollingUpdater(debClient).Update(context.Background(), UpdateRequest{})

	assert.NoError(t, err)
	assert.Empty(t, updated)
}

func TestHTTPUpdaterUpdateJobFailed(t *testing.T) {
	cases := map[string]struct {
		body     string
		contains string
	}{
		"with reason":    {`{"status":"failed","error":"cannot resolve lodash@9"}`, "Job job-1 failed: cannot resolve lodash@9"},
		"without reason": {`{"status":"failed"}`, "Job job-1 failed: no reason given"},
		"unknown status": {`{"status":"exploded"}`, `unknown status "exploded"`},
		"malformed":      {`not json`, "Malformed result"},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			debClient := testdata.NewDebClientMock()
			debClient.AddMockUriResponse(UpdateUri, respond(http.StatusOK, `{"jobId":"job-1"}`))
			debClient.AddMockUriResponse(ResultUri, respond(http.StatusOK, c.body))

			_, err := newPollingUpdater(debClient).Update(context.Background(), UpdateRequest{})

			assert.ErrorIs(t, err, ErrUpdateFailed)
			assert.ErrorContains(t, err, c.contains)
		})
	}
}

func TestHTTPUpdaterUpdateResultRequestFails(t *testing.T) {
	cases := map[string]testdata.MockResponse{
		"request error": {Error: errors.New("offline")},
		"error status":  respond(http.StatusNotFound, "no such job"),
	}

	for name, response := range cases {
		t.Run(name, func(t *testing.T) {
			debClient := testdata.NewDebClientMock()
			debClient.AddMockUriResponse(UpdateUri, respond(http.StatusOK, `{"jobId":"job-1"}`))
			debClient.AddMockUriResponse(ResultUri, response)

			_, err := newPollingUpdater(debClient).Update(context.Background(), UpdateRequest{})

			assert.ErrorIs(t, err, ErrUpdateFailed)
		})
	}
}

func TestHTTPUpdaterUpdateTimesOut(t *testing.T) {
	debClient := testdata.NewDebClientMock()
	debClient.AddMockUriResponse(UpdateUri, respond(http.StatusOK, `{"jobId":"job-1"}`))
	for i := 0; i < 1000; i++ {
		debClient.AddMockUriResponse(ResultUri, respond(http.StatusOK, `{"status":"processing"}`))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	_, err := newPollingUpdater(debClient).Update(ctx, UpdateRequest{})

	assert.ErrorIs(t, err, ErrUpdateTimeout)
	assert.ErrorContains(t, err, "job-1")
	assert.ErrorContains(t, err, "--timeout")
}

func TestHTTPUpdaterUpdateCancelledWhileWaiting(t *testing.T) {
	debClient := testdata.NewDebClientMock()
	debClient.AddMockUriResponse(UpdateUri, respond(http.StatusOK, `{"jobId":"job-1"}`))
	debClient.AddMockUriResponse(ResultUri, respond(http.StatusOK, `{"status":"processing"}`))
	ctx, cancel := context.WithCancel(context.Background())
	updater := HTTPUpdater{DebClient: debClient, PollInterval: time.Hour}

	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()
	_, err := updater.Update(ctx, UpdateRequest{})

	assert.ErrorIs(t, err, context.Canceled)
}

func TestHTTPUpdaterUpdateErrors(t *testing.T) {
	cases := map[string]testdata.MockResponse{
		"request error": {Error: errors.New("offline")},
		"error status":  respond(http.StatusInternalServerError, "oops"),
		"malformed":     respond(http.StatusOK, "not json"),
	}

	for name, response := range cases {
		t.Run(name, func(t *testing.T) {
			debClient := testdata.NewDebClientMock()
			debClient.AddMockUriResponse(UpdateUri, response)

			_, err := newPollingUpdater(debClient).Update(context.Background(), UpdateRequest{})

			assert.ErrorIs(t, err, ErrUpdateFailed)
		})
	}
}

func TestHTTPUpdaterCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	u := HTTPUpdater{DebClient: testdata.NewDebClientMock()}

	_, err := u.Upload(ctx, File{})
	assert.ErrorIs(t, err, context.Canceled)
	_, err = u.Update(ctx, UpdateRequest{})
	assert.ErrorIs(t, err, context.Canceled)
}
