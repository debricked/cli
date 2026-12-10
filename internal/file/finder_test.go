package file

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/debricked/cli/internal/auth"
	"github.com/debricked/cli/internal/client/testdata"
	ioFs "github.com/debricked/cli/internal/io"
	"github.com/stretchr/testify/assert"
)

type debClientMock struct{}

func (mock *debClientMock) Host() string {
	return "debricked.com"
}

func (mock *debClientMock) Post(_ string, _ string, _ *bytes.Buffer, _ int) (*http.Response, error) {
	return &http.Response{}, nil
}

func (mock *debClientMock) PostOnce(_ string, _ string, _ *bytes.Buffer) (*http.Response, error) {
	return &http.Response{}, nil
}

var authorized bool

func (mock *debClientMock) Get(_ string, _ string) (*http.Response, error) {
	var statusCode int
	var body io.ReadCloser = nil
	if authorized {
		statusCode = http.StatusOK
		formatsBytes, _ := json.Marshal(formatsMock)
		body = io.NopCloser(strings.NewReader(string(formatsBytes)))
	} else {
		statusCode = http.StatusForbidden
	}
	res := http.Response{
		Status:           "",
		StatusCode:       statusCode,
		Proto:            "",
		ProtoMajor:       0,
		ProtoMinor:       0,
		Header:           nil,
		Body:             body,
		ContentLength:    0,
		TransferEncoding: nil,
		Close:            false,
		Uncompressed:     false,
		Trailer:          nil,
		Request:          nil,
		TLS:              nil,
	}

	return &res, nil
}

func (mock *debClientMock) SetAccessToken(_ *string) {}

func (mock *debClientMock) ConfigureClientSettings(retry bool, timeout int) {}

func (mock *debClientMock) IsEnterpriseCustomer(silent bool) bool {
	return true
}

func (mock *debClientMock) Authenticator() auth.IAuthenticator {
	return nil
}

var finder *Finder

func setUp(auth bool) {
	finder, _ = NewFinder(&debClientMock{}, ioFs.FileSystem{})
	authorized = auth
}

func TestNewFinder(t *testing.T) {
	finder, err := NewFinder(nil, ioFs.FileSystem{})

	assert.NotNil(t, err)
	assert.Nil(t, finder)
	assert.ErrorContains(t, err, "client is nil")

	finder, err = NewFinder(testdata.NewDebClientMock(), ioFs.FileSystem{})
	assert.Nil(t, err)
	assert.NotNil(t, finder)
}

func TestGetSupportedFormats(t *testing.T) {
	setUp(true)
	formats, err := finder.GetSupportedFormats()
	assert.NoError(t, err)
	assert.GreaterOrEqual(t, len(formats), 1)
	for _, format := range formats {
		hasContent := format.ManifestFileRegex != nil || len(format.LockFileRegexes) > 0
		assert.True(t, hasContent, "failed to assert that format had content")
	}
}

func TestGetSupportedFormatsEndpointUnaccessible(t *testing.T) {
	setUp(false)
	formats, err := finder.GetSupportedFormats()
	assert.NoError(t, err)
	assert.GreaterOrEqual(t, len(formats), 1)
	for _, format := range formats {
		hasContent := format.ManifestFileRegex != nil || len(format.LockFileRegexes) > 0
		assert.True(t, hasContent, "failed to assert that format had content")
	}
}

func TestGetGroups(t *testing.T) {
	setUp(true)
	path := ""

	excludedFiles := []string{"testdata/go/go.mod", "testdata/misc/requirements.txt", "testdata/misc/Cargo.lock"}
	const nbrOfGroups = 12

	fileGroups, err := finder.GetGroups(
		DebrickedOptions{
			RootPath:     path,
			Exclusions:   []string{"testdata/go/*.mod", "testdata/misc/**"},
			Inclusions:   []string{"**/package.json"},
			LockFileOnly: false,
			Strictness:   StrictAll,
		},
	)
	assert.NoError(t, err)
	assert.Equalf(t, nbrOfGroups, fileGroups.Size(), "failed to assert that %d groups were created. %d was found", nbrOfGroups, fileGroups.Size())

	for _, fileGroup := range fileGroups.ToSlice() {
		hasContent := fileGroup.CompiledFormat != nil && (strings.Contains(fileGroup.ManifestFile, path) || len(fileGroup.LockFiles) > 0)
		assert.True(t, hasContent, "failed to assert that format had content")

		groupFiles := fileGroup.LockFiles
		groupFiles = append(groupFiles, fileGroup.ManifestFile)
		for _, groupFile := range groupFiles {
			for _, exFile := range excludedFiles {
				assert.NotEqualf(t, groupFile, exFile, "failed to assert that file was excluded")
			}
		}
	}
}

func TestGetGroupsPIP(t *testing.T) {
	setUp(true)
	path := "testdata/pip"
	const nbrOfGroups = 3

	fileGroups, err := finder.GetGroups(
		DebrickedOptions{
			RootPath:     path,
			Exclusions:   []string{},
			Inclusions:   []string{},
			LockFileOnly: false,
			Strictness:   StrictAll,
		},
	)

	assert.NoError(t, err)
	assert.Equalf(t, nbrOfGroups, fileGroups.Size(), "failed to assert that %d groups were created. %d was found", nbrOfGroups, fileGroups.Size())

	locksFound := make([]string, 0)
	manifestsFound := make([]string, 0)
	for _, fileGroup := range fileGroups.ToSlice() {
		lockFiles := fileGroup.LockFiles
		locksFound = append(locksFound, lockFiles...)
		manifestFile := fileGroup.ManifestFile
		manifestsFound = append(manifestsFound, manifestFile)
	}
	manifestsExpected := []string{"testdata/pip/requirements-dev.txt", "testdata/pip/requirements.txt", "testdata/pip/requirements.test.txt"}
	locksExpected := []string{"testdata/pip/requirements-dev.txt.pip.debricked.lock", "testdata/pip/requirements.txt.pip.debricked.lock"}
	sort.Strings(manifestsExpected)
	sort.Strings(locksExpected)
	sort.Strings(manifestsFound)
	sort.Strings(locksFound)
	t.Logf("manifest files expected: %s", manifestsExpected)
	t.Logf("manifest files found: %s, len: %d", manifestsFound, len(manifestsFound))
	t.Logf("lock files expected: %s", manifestsExpected)
	t.Logf("lock files found: %s, len: %d", locksFound, len(locksFound))
	for i := range manifestsExpected {
		found := filepath.ToSlash(filepath.Clean(manifestsFound[i]))
		expected := filepath.ToSlash(filepath.Clean(manifestsExpected[i]))
		assert.Truef(t, found == expected, "Manifest files do not match! Found: %s | Expected: %s", found, expected)
	}
	for i := range locksExpected {
		found := filepath.ToSlash(filepath.Clean(locksFound[i]))
		expected := filepath.ToSlash(filepath.Clean(locksExpected[i]))
		assert.Truef(t, found == expected, "Lock files do not match! Found: %s | Expected: %s", found, expected)
	}

}

func CaptureStdout(function func(options DebrickedOptions) (Groups, error), options DebrickedOptions) string {
	oldStdout := os.Stdout
	read, write, _ := os.Pipe()
	os.Stdout = write

	_, err := function(options)
	if err != nil {
		fmt.Printf("Error: %v\n", err)

		return ""
	}

	_ = write.Close()
	os.Stdout = oldStdout
	var buf bytes.Buffer
	_, err = io.Copy(&buf, read)
	if err != nil {
		fmt.Printf("Error: %v\n", err)

		return ""
	}

	return buf.String()
}

func TestGetGroupsAllExcluded(t *testing.T) {
	setUp(true)

	options := DebrickedOptions{
		RootPath:     "testdata/misc",
		Exclusions:   []string{"**/**"},
		Inclusions:   []string{"**/**.zip"},
		LockFileOnly: false,
		Strictness:   StrictAll,
	}
	actualOutput := CaptureStdout(finder.GetGroups, options)

	expectedStart := "The following files were excluded, resulting in no dependency files found."
	if !strings.Contains(actualOutput, expectedStart) {
		t.Errorf("Expected %q but got %q", expectedStart, actualOutput)
	}
	expectedEnd := "Change the inclusion and exclusion options if a file or directory was missed."
	if !strings.Contains(actualOutput, expectedEnd) {
		t.Errorf("Expected %q but got %q", expectedEnd, actualOutput)
	}
	expectedCompressionWarning := "Compressed file found, but contained files cannot be scanned. Decompress to scan content."
	if !strings.Contains(actualOutput, expectedCompressionWarning) {
		t.Errorf("Expected %q but got %q", expectedCompressionWarning, actualOutput)
	}
	expectedExcludedDependencyFile := "requirements.txt"
	if !strings.Contains(actualOutput, expectedExcludedDependencyFile) {
		t.Errorf("Expected %q but got %q", expectedExcludedDependencyFile, actualOutput)
	}
	expectedSkippedCompressedFile := "zipped.zip"
	if !strings.Contains(actualOutput, expectedSkippedCompressedFile) {
		t.Errorf("Expected %q but got %q", expectedExcludedDependencyFile, actualOutput)
	}
}

func TestGetGroupsAllExcludedByStrictness(t *testing.T) {
	setUp(true)

	options := DebrickedOptions{
		RootPath:     "testdata/misc",
		Exclusions:   []string{"**/composer.**"}, //the only manifest+lock pair in testdata/misc
		Inclusions:   []string{},
		LockFileOnly: false,
		Strictness:   StrictPairs,
	}
	actualOutput := CaptureStdout(finder.GetGroups, options)

	// Define the expected output
	expectedStart := "The following files and directories were filtered out by strictness flag, resulting in no file matches."

	// Compare the actual output to the expected output
	if !strings.Contains(actualOutput, expectedStart) {
		t.Errorf("Expected %q but got %q", expectedStart, actualOutput)
	}
}

func TestGetGroupsWithOnlyLockFiles(t *testing.T) {
	setUp(true)
	path := "testdata/misc"
	const nbrOfGroups = 2
	fileGroups, err := finder.GetGroups(
		DebrickedOptions{
			RootPath:     path,
			Exclusions:   []string{"**/requirements*.txt", "**/composer.json", "**/composer.lock", "**/go.mod"},
			Inclusions:   []string{},
			LockFileOnly: false,
			Strictness:   StrictAll,
		},
	)

	assert.NoError(t, err)
	assert.Equalf(t, nbrOfGroups, fileGroups.Size(), "failed to assert that %d groups were created. %d was found", nbrOfGroups, fileGroups.Size())

	fileGroup := fileGroups.groups[0]
	assert.False(t, fileGroup.HasFile(), "failed to assert that file group lacked file")
	assert.Len(t, fileGroup.LockFiles, 1, "failed to assert that there was one related file")

	file := fileGroup.GetAllFiles()[0]

	assert.Contains(t, file, "Cargo.lock", "failed to assert that the related file was Cargo.lock")
}

func TestGetGroupsSPDX(t *testing.T) {
	setUp(true)
	dir := t.TempDir()
	spdxFile := filepath.Join(dir, "example.spdx.json")
	if err := os.WriteFile(spdxFile, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	// A non-SPDX json file in the same dir must not be discovered.
	if err := os.WriteFile(filepath.Join(dir, "notes.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}

	const nbrOfGroups = 1
	fileGroups, err := finder.GetGroups(
		DebrickedOptions{
			RootPath:     dir,
			Exclusions:   []string{},
			Inclusions:   []string{},
			LockFileOnly: false,
			Strictness:   StrictAll,
		},
	)

	assert.NoError(t, err)
	assert.Equalf(t, nbrOfGroups, fileGroups.Size(), "failed to assert that %d groups were created. %d was found", nbrOfGroups, fileGroups.Size())

	fileGroup := fileGroups.groups[0]
	assert.False(t, fileGroup.HasFile(), "failed to assert that SPDX group lacked a manifest file")
	assert.Len(t, fileGroup.LockFiles, 1, "failed to assert that there was one SPDX lock file")
	assert.Contains(t, fileGroup.GetAllFiles()[0], "example.spdx.json", "failed to assert that the SPDX file was discovered")
}

func TestGetGroupsWithTwoFileMatchesInSameDir(t *testing.T) {
	setUp(true)
	const nbrOfGroups = 3
	fileGroups, err := finder.GetGroups(
		DebrickedOptions{
			RootPath:     "testdata/pip",
			Exclusions:   []string{},
			Inclusions:   []string{},
			LockFileOnly: false,
			Strictness:   StrictAll,
		},
	)
	assert.NoError(t, err)
	assert.Equalf(t, nbrOfGroups, fileGroups.Size(), "failed to assert that %d groups were created. %d was found", nbrOfGroups, fileGroups.Size())

	var files []string
	for _, fg := range fileGroups.groups {
		if strings.Contains(fg.ManifestFile, "requirements.test.txt") {
			assert.Len(t, fg.LockFiles, 0)
		} else {
			assert.Len(t, fg.LockFiles, 1)
			relatedFile := fg.LockFiles[0]
			if strings.Contains(fg.ManifestFile, "requirements.txt") {
				assert.Contains(t, relatedFile, "requirements.txt.pip.debricked.lock")
			} else {
				assert.Contains(t, relatedFile, "requirements-dev.txt.pip.debricked.lock")
			}
		}
		files = append(files, filepath.Base(fg.ManifestFile))

	}

	assert.Contains(t, files, "requirements.txt")
	assert.Contains(t, files, "requirements-dev.txt")
}

func TestGetDebrickedConfig(t *testing.T) {
	path := "testdata"
	configPath := finder.GetConfigPath(path, nil, nil)
	assert.Equal(t, filepath.Join("testdata", "misc", "debricked-config.yaml"), configPath)
}

func TestGetGroupsWithStrictFlag(t *testing.T) {
	setUp(true)
	cases := []struct {
		name                   string
		strictness             int
		testedGroupIndex       int
		expectedNumberOfGroups int
		expectedManifestFile   string
		expectedLockFiles      []string
	}{
		{
			name:                   "StrictnessSetTo0",
			strictness:             StrictAll,
			testedGroupIndex:       3,
			expectedNumberOfGroups: 11,
			expectedManifestFile:   "composer.json",
			expectedLockFiles:      []string{"composer.lock", "go.mod", "Cargo.lock", "requirements.txt.pip.debricked"},
		},
		{
			name:                   "StrictnessSetTo1",
			strictness:             StrictLockAndPairs,
			testedGroupIndex:       1,
			expectedNumberOfGroups: 6,
			expectedManifestFile:   "",
			expectedLockFiles: []string{
				"composer.lock", "composer.lock", "go.mod", "Cargo.lock", "requirements.txt.pip.debricked", "requirements-dev.txt.pip.debricked",
			},
		},
		{
			name:                   "StrictnessSetTo2",
			strictness:             StrictPairs,
			testedGroupIndex:       0,
			expectedNumberOfGroups: 4,
			expectedManifestFile:   "composer.json",
			expectedLockFiles: []string{
				"composer.lock", "requirements-dev.txt.pip.debricked.lock", "requirements.txt.pip.debricked.lock",
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			filePath := "testdata"
			fileGroups, err := finder.GetGroups(
				DebrickedOptions{
					RootPath:     filePath,
					Exclusions:   []string{"**/node_modules/**", "**/workspace/**"},
					Inclusions:   []string{},
					LockFileOnly: false,
					Strictness:   c.strictness,
				},
			)
			fileGroup := fileGroups.groups[c.testedGroupIndex]

			assert.Nilf(t, err, "failed to assert that no error occurred. Error: %s", err)
			assert.NotNilf(t, fileGroup, "failed to find group with index: %d", c.testedGroupIndex)
			assert.Equalf(
				t,
				c.expectedNumberOfGroups,
				fileGroups.Size(),
				"failed to assert that %d groups were created. %d were found",
				c.expectedNumberOfGroups,
				fileGroups.Size(),
			)
			assert.Containsf(
				t,
				fileGroup.ManifestFile,
				c.expectedManifestFile,
				"actual manifest file %s doesn't match expected %s",
				fileGroup.ManifestFile,
				c.expectedManifestFile,
			)
			var expectedLockFiles []string
			copy(expectedLockFiles, c.expectedLockFiles)
			sort.Strings(expectedLockFiles)
			lockFiles := make([]string, len(fileGroup.LockFiles))
			for i, filePath := range fileGroup.LockFiles {
				lockFiles[i] = path.Base(filePath)
			}
			sort.Strings(lockFiles)
			if len(expectedLockFiles) > 0 {
				for i := range expectedLockFiles {
					assert.Containsf(
						t,
						lockFiles[i],
						expectedLockFiles[i], // #nosec G602 -- test data lengths are asserted to match earlier in the test
						"actual lock file %s doesn't match expected %s",
						lockFiles[i],
						expectedLockFiles[i], // #nosec G602 -- test data lengths are asserted to match earlier in the test
					)
				}
			}
		})
	}
}

func writeCondaFixture(t *testing.T, root, relPath string) string {
	t.Helper()
	p := filepath.Join(root, relPath)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("dependencies: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	return p
}

func findCondaFormat(t *testing.T, formats []*CompiledFormat) *CompiledFormat {
	t.Helper()
	for _, format := range formats {
		if format.ManifestFileRegex != nil && format.ManifestFileRegex.String() == CondaManifestFileRegex {
			return format
		}
	}
	t.Fatal("failed to find Conda format among supported formats")

	return nil
}

func TestGetSupportedFormatsIncludesConda(t *testing.T) {
	for _, serviceUp := range []bool{true, false} {
		setUp(serviceUp)
		formats, err := finder.GetSupportedFormats()
		assert.NoError(t, err)

		conda := findCondaFormat(t, formats)
		assert.Same(t, conda, formats[0], "Conda format must take precedence over server-provided formats")
	}
}

func TestCondaFormatFileDetection(t *testing.T) {
	setUp(true)
	formats, err := finder.GetSupportedFormats()
	assert.NoError(t, err)
	conda := findCondaFormat(t, formats)

	cases := []struct {
		name     string
		manifest bool
		lock     bool
	}{
		{"environment.yml", true, false},
		{"environment.yaml", true, false},
		{"conda-lock.yml", false, true},
		{"conda-lock.yaml", false, true},
		{"linux-64.conda-lock.yml", false, true},
		{"osx-arm64.conda-lock.yaml", false, true},
		{"Environment.yml", false, false},
		{"my-environment.yml", false, false},
		{"environment.yml.bak", false, false},
		{"environment.json", false, false},
		{"a.b.conda-lock.yml", false, false},
		{"conda-lock.toml", false, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.manifest, conda.MatchFile(c.name))
			assert.Equal(t, c.lock, conda.MatchLockFile(c.name))
		})
	}
}

func TestGetGroupsConda(t *testing.T) {
	root := t.TempDir()
	env := writeCondaFixture(t, root, "ml/environment.yml")
	lock := writeCondaFixture(t, root, "ml/conda-lock.yml")
	platformLock := writeCondaFixture(t, root, "ml/linux-64.conda-lock.yml")
	envYaml := writeCondaFixture(t, root, "science/environment.yaml")
	orphanLock := writeCondaFixture(t, root, "locked/conda-lock.yaml")
	writeCondaFixture(t, root, "ml/my-environment.yml")

	for _, serviceUp := range []bool{true, false} {
		setUp(serviceUp)
		fileGroups, err := finder.GetGroups(DebrickedOptions{RootPath: root, Strictness: StrictAll})
		assert.NoError(t, err)
		assert.Equal(t, 3, fileGroups.Size())

		byManifest := map[string]Group{}
		for _, g := range fileGroups.ToSlice() {
			byManifest[g.ManifestFile] = g
		}

		assert.ElementsMatch(t, []string{lock, platformLock}, byManifest[env].LockFiles)
		assert.Empty(t, byManifest[envYaml].LockFiles)
		assert.Equal(t, []string{orphanLock}, byManifest[""].LockFiles)
		assert.ElementsMatch(t, []string{env, lock, platformLock, envYaml, orphanLock}, fileGroups.GetFiles())
	}
}

func TestGetGroupsCondaStrictness(t *testing.T) {
	setUp(true)
	root := t.TempDir()
	env := writeCondaFixture(t, root, "ml/environment.yml")
	lock := writeCondaFixture(t, root, "ml/conda-lock.yml")
	writeCondaFixture(t, root, "science/environment.yaml")
	orphanLock := writeCondaFixture(t, root, "locked/conda-lock.yml")

	fileGroups, err := finder.GetGroups(DebrickedOptions{RootPath: root, Strictness: StrictLockAndPairs})
	assert.NoError(t, err)
	assert.ElementsMatch(t, []string{env, lock, orphanLock}, fileGroups.GetFiles())

	fileGroups, err = finder.GetGroups(DebrickedOptions{RootPath: root, Strictness: StrictPairs})
	assert.NoError(t, err)
	assert.ElementsMatch(t, []string{env, lock}, fileGroups.GetFiles())

	fileGroups, err = finder.GetGroups(DebrickedOptions{RootPath: root, LockFileOnly: true})
	assert.NoError(t, err)
	assert.ElementsMatch(t, []string{lock, orphanLock}, fileGroups.GetFiles())
}
