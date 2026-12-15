package upload

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/debricked/cli/internal/auth"
	"github.com/debricked/cli/internal/client"
	"github.com/debricked/cli/internal/file"
	"github.com/debricked/cli/internal/git"
	ioFs "github.com/debricked/cli/internal/io"
	"github.com/stretchr/testify/assert"
)

type uploadedPart struct {
	fileName     string
	relativePath string
	content      []byte
}

type capturingClient struct {
	mu    sync.Mutex
	parts []uploadedPart
}

func (c *capturingClient) Post(uri string, contentType string, body *bytes.Buffer, _ int) (*http.Response, error) {
	if uri == "/api/1.0/open/uploads/dependencies/files" {
		part, err := parseUploadedPart(contentType, body)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		c.parts = append(c.parts, part)
		c.mu.Unlock()
	}

	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ciUploadId": 1}`))}, nil
}

func (c *capturingClient) PostOnce(_ string, _ string, _ *bytes.Buffer) (*http.Response, error) {
	return nil, errors.New("unexpected PostOnce")
}

func (c *capturingClient) Get(_ string, _ string) (*http.Response, error) {
	return nil, errors.New("offline")
}

func (c *capturingClient) SetAccessToken(_ *string) {}

func (c *capturingClient) IsEnterpriseCustomer(_ bool) bool { return true }

func (c *capturingClient) Host() string { return "debricked.com" }

func (c *capturingClient) Authenticator() auth.IAuthenticator { return nil }

func parseUploadedPart(contentType string, body *bytes.Buffer) (uploadedPart, error) {
	var part uploadedPart
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return part, err
	}
	// uploadFile posts before closing the multipart writer, so the closing boundary is added here.
	data := append(bytes.Clone(body.Bytes()), []byte("\r\n--"+params["boundary"]+"--\r\n")...)
	reader := multipart.NewReader(bytes.NewReader(data), params["boundary"])
	for {
		p, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return part, nil
		}
		if err != nil {
			return part, err
		}
		value, err := io.ReadAll(p)
		if err != nil {
			return part, err
		}
		switch p.FormName() {
		case "fileData":
			part.fileName = p.FileName()
			part.content = value
		case "fileRelativePath":
			part.relativePath = string(value)
		}
	}
}

func TestUploadCondaFiles(t *testing.T) {
	root := filepath.Join("testdata", "conda")
	envFile := filepath.Join(root, "environment.yml")
	lockFile := filepath.Join(root, "conda-lock.yml")

	c := &capturingClient{}
	var debClient client.IDebClient = c
	finder, err := file.NewFinder(debClient, ioFs.FileSystem{})
	assert.NoError(t, err)

	groups, err := finder.GetGroups(file.DebrickedOptions{RootPath: root, Strictness: file.StrictAll})
	assert.NoError(t, err)
	assert.Equal(t, 1, groups.Size())
	group := groups.ToSlice()[0]
	assert.Equal(t, envFile, group.ManifestFile)
	assert.Equal(t, []string{lockFile}, group.LockFiles)

	metaObj, err := git.NewMetaObject("", "repository-name", "commit-name", "", "", "")
	assert.NoError(t, err)
	batch := newUploadBatch(&debClient, groups, metaObj, "CLI", 10*60, true, &DebrickedConfig{}, true, false, false)

	assert.NoError(t, batch.upload())
	assert.Equal(t, 1, batch.ciUploadId)

	uploaded := map[string]uploadedPart{}
	for _, p := range c.parts {
		uploaded[p.fileName] = p
	}
	assert.Len(t, uploaded, 2)
	for name, path := range map[string]string{"environment.yml": envFile, "conda-lock.yml": lockFile} {
		p, ok := uploaded[name]
		if !assert.Truef(t, ok, "%s was not uploaded", name) {
			continue
		}
		// Both files share the same relative path so the service can pair the lock file with its environment.
		assert.Equal(t, root, p.relativePath)
		expected, readErr := os.ReadFile(path) // #nosec G304 -- path is a fixed test fixture path
		assert.NoError(t, readErr)
		assert.Equal(t, expected, p.content)
	}
	// Nested pip dependencies are uploaded verbatim so the service can resolve them as PyPI packages.
	assert.Contains(t, string(uploaded["environment.yml"].content), "- pip:\n      - requests==2.31.0")
	assert.Contains(t, string(uploaded["conda-lock.yml"].content), "manager: pip")
}

func TestUploadCondaEnvironmentYaml(t *testing.T) {
	root := t.TempDir()
	envFile := filepath.Join(root, "environment.yaml")
	assert.NoError(t, os.WriteFile(envFile, []byte("dependencies:\n  - numpy\n"), 0o600))

	c := &capturingClient{}
	var debClient client.IDebClient = c
	finder, err := file.NewFinder(debClient, ioFs.FileSystem{})
	assert.NoError(t, err)
	groups, err := finder.GetGroups(file.DebrickedOptions{RootPath: root, Strictness: file.StrictAll})
	assert.NoError(t, err)
	assert.Equal(t, []string{envFile}, groups.GetFiles())

	metaObj, err := git.NewMetaObject("", "repository-name", "commit-name", "", "", "")
	assert.NoError(t, err)
	batch := newUploadBatch(&debClient, groups, metaObj, "CLI", 10*60, true, &DebrickedConfig{}, true, false, false)

	assert.NoError(t, batch.upload())
	if assert.Len(t, c.parts, 1) {
		assert.Equal(t, "environment.yaml", c.parts[0].fileName)
	}
}
