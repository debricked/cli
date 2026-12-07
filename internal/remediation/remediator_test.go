package remediation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/debricked/cli/internal/file"
	fileTestdata "github.com/debricked/cli/internal/file/testdata"
	"github.com/debricked/cli/internal/remediation/source"
	"github.com/debricked/cli/internal/remediation/updater"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
)

type sourceMock struct {
	recommendations []source.Recommendation
	err             error
	request         source.Request
}

func (m *sourceMock) GetRecommendations(_ context.Context, request source.Request) ([]source.Recommendation, error) {
	m.request = request

	return m.recommendations, m.err
}

// updaterMock returns fixed responses and records what it was sent.
type updaterMock struct {
	uploaded  []updater.File
	requests  []updater.UpdateRequest
	uploadErr error
	updateErr error
	// respond builds the response from the IDs of the uploaded files, by path.
	respond func(idsByPath map[string]string) []updater.UpdatedFile
}

func (m *updaterMock) Upload(_ context.Context, f updater.File) (string, error) {
	if m.uploadErr != nil {
		return "", m.uploadErr
	}
	m.uploaded = append(m.uploaded, f)

	return "id-" + f.Path, nil
}

func (m *updaterMock) Update(_ context.Context, request updater.UpdateRequest) ([]updater.UpdatedFile, error) {
	m.requests = append(m.requests, request)
	if m.updateErr != nil {
		return nil, m.updateErr
	}
	ids := map[string]string{}
	for _, id := range request.FileIDs {
		ids[id[len("id-"):]] = id
	}
	if m.respond == nil {
		return nil, nil
	}

	return m.respond(ids), nil
}

const manifestContent = "{\n  \"dependencies\": {\n    \"lodash\": \"^4.17.20\"\n  }\n}\n"
const lockContent = "{\n  \"packages\": {\n    \"node_modules/lodash\": {\n      \"version\": \"4.17.20\"\n    }\n  }\n}\n"

// newRepository creates a git repository with an origin remote and one commit of the files.
func newRepository(t *testing.T, files map[string]string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false)
	assert.NoError(t, err)
	_, err = repo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{"https://github.com/org/repo.git"}})
	assert.NoError(t, err)

	worktree, err := repo.Worktree()
	assert.NoError(t, err)
	for path, content := range files {
		assert.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.Dir(path)), 0700))
		assert.NoError(t, os.WriteFile(filepath.Join(dir, path), []byte(content), 0600))
		_, err = worktree.Add(path)
		assert.NoError(t, err)
	}
	hash, err := worktree.Commit("init", &git.CommitOptions{
		Author: &object.Signature{Name: "test", Email: "test@example.com", When: time.Now()},
	})
	assert.NoError(t, err)

	return dir, hash.String()
}

func npmRepository(t *testing.T) (string, string) {
	return newRepository(t, map[string]string{
		"package.json":           manifestContent,
		"package-lock.json":      lockContent,
		"web/package.json":       manifestContent,
		"web/yarn.lock":          "lodash@^4.17.20:\n  version \"4.17.20\"\n",
		"svc/go.mod":             "module svc\n",
		"untouched/package.json": manifestContent,
	})
}

func npmFinder(dir string) *fileTestdata.FinderMock {
	groups := file.Groups{}
	groups.Add(*file.NewGroup(filepath.Join(dir, "package.json"), nil, []string{filepath.Join(dir, "package-lock.json")}))
	groups.Add(*file.NewGroup(filepath.Join(dir, "web/package.json"), nil, []string{filepath.Join(dir, "web/yarn.lock")}))
	groups.Add(*file.NewGroup(filepath.Join(dir, "svc/go.mod"), nil, nil))
	groups.Add(*file.NewGroup("", nil, []string{filepath.Join(dir, "orphan.lock")}))
	finder := fileTestdata.NewFinderMock()
	finder.SetGetGroupsReturnMock(groups, nil)

	return finder
}

var lodash = source.Recommendation{VulnerabilityID: "1", Ecosystem: "npm", Package: "lodash", CurrentVersion: "4.17.20", FixedVersion: "4.17.21"}

func read(t *testing.T, dir, path string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(dir, path))
	assert.NoError(t, err)

	return string(content)
}

func TestRemediateNotRepository(t *testing.T) {
	_, err := NewRemediator(fileTestdata.NewFinderMock(), &sourceMock{}, &updaterMock{}).Remediate(
		context.Background(),
		Options{RootPath: t.TempDir()},
	)

	assert.ErrorIs(t, err, ErrNotRepository)
}

func TestRemediatePlansTargetsAndSkips(t *testing.T) {
	dir, commit := npmRepository(t)
	mock := &sourceMock{recommendations: []source.Recommendation{
		lodash,
		{VulnerabilityID: "2", Ecosystem: "yarn", Package: "minimist", FixedVersion: "1.2.6", ManifestHints: []string{"web/package.json"}},
		{VulnerabilityID: "3", Ecosystem: "golang", Package: "golang.org/x/net", FixedVersion: "0.23.0"},
		{VulnerabilityID: "4", Ecosystem: "npm", Package: "left-pad"},
		{VulnerabilityID: "5", Ecosystem: "npm", Package: "x", FixedVersion: "1.0.0", ManifestHints: []string{"missing/package.json"}},
	}}

	result, err := NewRemediator(npmFinder(dir), mock, &updaterMock{}).Remediate(context.Background(), Options{
		RootPath:        dir,
		DryRun:          true,
		Vulnerabilities: []string{"1"},
	})

	assert.NoError(t, err)
	assert.Equal(t, "org/repo", result.Repository)
	assert.Equal(t, commit, result.Commit)
	assert.Equal(t, source.Request{Repository: "org/repo", Commit: commit, Vulnerabilities: []string{"1"}}, mock.request)

	assert.Len(t, result.Targets, 2)
	assert.Equal(t, []string{"package.json", "web/package.json"}, result.Targets[0].Manifests)
	assert.Equal(t, []string{"web/package.json"}, result.Targets[1].Manifests, "manifest hints narrow the targets")

	reasons := map[string]string{}
	for _, skip := range result.Skipped {
		reasons[skip.Recommendation.VulnerabilityID] = skip.Reason
	}
	assert.Equal(t, map[string]string{
		"3": `ecosystem "golang" is not supported by the remediation service yet`,
		"4": "no fixed version available",
		"5": "no matching manifest found in the repository",
	}, reasons)
	assert.Equal(t, StatusNoRemediation, result.Status, "the updater mock changes nothing")
}

func TestRemediateUploadsEachFileAndSendsPackages(t *testing.T) {
	dir, commit := npmRepository(t)
	mock := &updaterMock{}
	recommendations := []source.Recommendation{
		lodash,
		{VulnerabilityID: "2", Ecosystem: "npm", Package: "lodash", FixedVersion: "4.17.30"},
		{VulnerabilityID: "3", Ecosystem: "npm", Package: "lodash", FixedVersion: "4.17.25"},
		{VulnerabilityID: "4", Ecosystem: "npm", Package: "minimist", FixedVersion: "1.2.6", ManifestHints: []string{"package.json"}},
	}

	_, err := NewRemediator(npmFinder(dir), &sourceMock{recommendations: recommendations}, mock).Remediate(
		context.Background(),
		Options{RootPath: dir, DryRun: true},
	)

	assert.NoError(t, err)
	assert.Len(t, mock.uploaded, 4)
	assert.Equal(t, "package.json", mock.uploaded[0].Path)
	assert.Equal(t, manifestContent, string(mock.uploaded[0].Content))
	assert.Equal(t, "org/repo", mock.uploaded[0].Repository)
	assert.Equal(t, commit, mock.uploaded[0].Commit)
	assert.Equal(t, "package-lock.json", mock.uploaded[1].Path)
	assert.Equal(t, "web/package.json", mock.uploaded[2].Path)
	assert.Equal(t, "web/yarn.lock", mock.uploaded[3].Path)

	assert.Equal(t, []updater.UpdateRequest{
		{
			FileIDs:  []string{"id-package.json", "id-package-lock.json"},
			Packages: []updater.Package{{Name: "lodash", Version: "4.17.30"}, {Name: "minimist", Version: "1.2.6"}},
		},
		{
			FileIDs:  []string{"id-web/package.json", "id-web/yarn.lock"},
			Packages: []updater.Package{{Name: "lodash", Version: "4.17.30"}},
		},
	}, mock.requests, "the highest fixed version of a package wins")
}

func TestRemediateDryRunWritesNothing(t *testing.T) {
	dir, _ := npmRepository(t)

	result, err := NewRemediator(npmFinder(dir), &sourceMock{recommendations: []source.Recommendation{lodash}}, updater.NewLocalUpdater()).Remediate(
		context.Background(),
		Options{RootPath: dir, DryRun: true},
	)

	assert.NoError(t, err)
	assert.Equal(t, StatusDryRun, result.Status)
	paths := []string{}
	for _, change := range result.Changes {
		paths = append(paths, change.Path)
	}
	assert.Equal(t, []string{"package-lock.json", "package.json", "web/package.json"}, paths)
	assert.Equal(t, manifestContent, read(t, dir, "package.json"))
	assert.Equal(t, lockContent, read(t, dir, "package-lock.json"))
}

func TestRemediateWritesUpdatedFiles(t *testing.T) {
	dir, _ := npmRepository(t)

	result, err := NewRemediator(npmFinder(dir), &sourceMock{recommendations: []source.Recommendation{lodash}}, updater.NewLocalUpdater()).Remediate(
		context.Background(),
		Options{RootPath: dir},
	)

	assert.NoError(t, err)
	assert.Equal(t, StatusApplied, result.Status)
	assert.Contains(t, read(t, dir, "package.json"), `"lodash": "^4.17.21"`)
	assert.Contains(t, read(t, dir, "web/package.json"), `"lodash": "^4.17.21"`)
	assert.Contains(t, read(t, dir, "package-lock.json"), `"version": "4.17.21"`)
	assert.Equal(t, manifestContent, read(t, dir, "untouched/package.json"))
}

func TestRemediateRefusesUncommittedFiles(t *testing.T) {
	dir, _ := npmRepository(t)
	assert.NoError(t, os.WriteFile(filepath.Join(dir, "package-lock.json"), []byte("{}"), 0600))
	mock := &updaterMock{}

	_, err := NewRemediator(npmFinder(dir), &sourceMock{recommendations: []source.Recommendation{lodash}}, mock).Remediate(
		context.Background(),
		Options{RootPath: dir},
	)

	assert.ErrorIs(t, err, ErrUncommitted)
	assert.ErrorContains(t, err, "package-lock.json")
	assert.Empty(t, mock.uploaded, "nothing is sent before the check")
}

func TestRemediateDryRunAllowsUncommittedFiles(t *testing.T) {
	dir, _ := npmRepository(t)
	assert.NoError(t, os.WriteFile(filepath.Join(dir, "package-lock.json"), []byte("{}"), 0600))

	_, err := NewRemediator(npmFinder(dir), &sourceMock{recommendations: []source.Recommendation{lodash}}, &updaterMock{}).Remediate(
		context.Background(),
		Options{RootPath: dir, DryRun: true},
	)

	assert.NoError(t, err)
}

func TestRemediateUpdateFailureWritesNothing(t *testing.T) {
	cases := map[string]*updaterMock{
		"upload": {uploadErr: errors.New("upload failed")},
		"update": {updateErr: errors.New("update failed")},
		"unknown file id": {respond: func(map[string]string) []updater.UpdatedFile {
			return []updater.UpdatedFile{{FileID: "other", Content: "{}"}}
		}},
	}

	for name, mock := range cases {
		t.Run(name, func(t *testing.T) {
			dir, _ := npmRepository(t)

			result, err := NewRemediator(npmFinder(dir), &sourceMock{recommendations: []source.Recommendation{lodash}}, mock).Remediate(
				context.Background(),
				Options{RootPath: dir},
			)

			assert.NoError(t, err)
			assert.Equal(t, StatusFailed, result.Status)
			assert.False(t, result.HasFailedValidation())
			assert.Len(t, result.Failed, 2)
			assert.Equal(t, StageUpdate, result.Failed[0].Stage)
			assert.Equal(t, manifestContent, read(t, dir, "package.json"))
		})
	}
}

func TestRemediateValidationFailureWritesNothing(t *testing.T) {
	dir, _ := npmRepository(t)
	mock := &updaterMock{respond: func(ids map[string]string) []updater.UpdatedFile {
		if id, ok := ids["package-lock.json"]; ok {
			return []updater.UpdatedFile{{FileID: ids["package.json"], Content: "{}"}, {FileID: id, Content: "{broken"}}
		}

		return []updater.UpdatedFile{{FileID: ids["web/package.json"], Content: `{"ok":true}`}}
	}}

	result, err := NewRemediator(npmFinder(dir), &sourceMock{recommendations: []source.Recommendation{lodash}}, mock).Remediate(
		context.Background(),
		Options{RootPath: dir},
	)

	assert.NoError(t, err)
	assert.Equal(t, StatusFailed, result.Status)
	assert.True(t, result.HasFailedValidation())
	assert.Equal(t, []Failure{{Manifest: "package.json", Path: "package-lock.json", Stage: StageValidate, Reason: "the updated file is not valid. content is not valid for this file type"}}, result.Failed)
	assert.Equal(t, manifestContent, read(t, dir, "package.json"))
	assert.Equal(t, manifestContent, read(t, dir, "web/package.json"), "nothing is written when any manifest fails")
}

func TestRemediateExplicitRepositoryAndCommit(t *testing.T) {
	dir, _ := npmRepository(t)
	mock := &sourceMock{}

	result, err := NewRemediator(npmFinder(dir), mock, &updaterMock{}).Remediate(context.Background(), Options{
		RootPath: dir, Repository: "custom/name", Commit: "deadbeef",
	})

	assert.NoError(t, err)
	assert.Equal(t, StatusNoRemediation, result.Status)
	assert.Equal(t, "custom/name", mock.request.Repository)
	assert.Equal(t, "deadbeef", mock.request.Commit)
}

func TestRemediateSourceFileUsesLocalUpdater(t *testing.T) {
	dir, _ := npmRepository(t)
	path := filepath.Join(t.TempDir(), "recommendations.json")
	assert.NoError(t, os.WriteFile(path, []byte(`{"recommendations":[{"vulnerabilityId":"1","ecosystem":"npm","package":"lodash","fixedVersion":"4.17.21"}]}`), 0600))
	service := &updaterMock{uploadErr: errors.New("the service must not be called")}

	result, err := NewRemediator(npmFinder(dir), &sourceMock{err: errors.New("the service must not be called")}, service).Remediate(
		context.Background(),
		Options{RootPath: dir, SourceFile: path},
	)

	assert.NoError(t, err)
	assert.Equal(t, StatusApplied, result.Status)
	assert.Contains(t, read(t, dir, "package.json"), `"lodash": "^4.17.21"`)
}

func TestRemediateSourceError(t *testing.T) {
	dir, _ := npmRepository(t)

	_, err := NewRemediator(npmFinder(dir), &sourceMock{err: source.ErrSourceUnavailable}, &updaterMock{}).Remediate(
		context.Background(),
		Options{RootPath: dir},
	)

	assert.ErrorIs(t, err, source.ErrSourceUnavailable)
}

func TestRemediateFinderError(t *testing.T) {
	dir, _ := npmRepository(t)
	finder := fileTestdata.NewFinderMock()
	finder.SetGetGroupsReturnMock(file.Groups{}, errors.New("finder failed"))

	_, err := NewRemediator(finder, &sourceMock{}, &updaterMock{}).Remediate(context.Background(), Options{RootPath: dir})

	assert.ErrorContains(t, err, "finder failed")
}

func TestManifestGroupsAttachesStrayLockFiles(t *testing.T) {
	groups := []file.Group{
		{ManifestFile: "root/web/package.json", LockFiles: []string{"root/web/npm-shrinkwrap.json"}},
		{ManifestFile: "root/web/composer.json"},
		{ManifestFile: "root/web/npm-shrinkwrap.json"},
		{ManifestFile: "root/api/package.json", LockFiles: []string{"root/api/package-lock.json"}},
		{ManifestFile: "root/orphan/npm-shrinkwrap.json"},
		{ManifestFile: "root/php/composer.json"},
		{ManifestFile: "root/php/npm-shrinkwrap.json"},
	}

	manifests := manifestGroups("root", groups)

	assert.Equal(t, []manifestGroup{
		{manifest: "api/package.json", lockFiles: []string{"api/package-lock.json"}},
		{manifest: "orphan/npm-shrinkwrap.json", lockFiles: []string{}},
		{manifest: "php/composer.json", lockFiles: []string{}},
		{manifest: "php/npm-shrinkwrap.json", lockFiles: []string{}},
		{manifest: "web/composer.json", lockFiles: []string{}},
		{manifest: "web/package.json", lockFiles: []string{"web/npm-shrinkwrap.json"}},
	}, manifests)
}
