package file

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigExclusions(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "debricked-config.yaml")
	yaml := "exclusions:\n  - '**/folder/package-lock.json'\n  - '**/generated/**'\nruntimes:\n  - name: php\n    version: '8.3.0'\n"
	require.NoError(t, os.WriteFile(configPath, []byte(yaml), 0600))
	existing := []string{"**/vendor/**"}

	patterns, selected, err := ConfigExclusions(root, existing, nil)
	require.NoError(t, err)
	assert.Equal(t, configPath, selected)
	assert.Equal(t, []string{"**/vendor/**", "**/folder/package-lock.json", "**/generated/**"}, patterns)
	assert.Equal(t, []string{"**/vendor/**"}, existing)
	assert.True(t, Excluded(patterns, nil, filepath.Join(root, "folder", "package-lock.json")))
	assert.False(t, Excluded(patterns, nil, filepath.Join(root, "other", "package-lock.json")))
	assert.True(t, Excluded(patterns, nil, filepath.Join(root, "generated", "go.mod")))
	assert.False(t, Excluded(patterns, []string{"**/folder/package-lock.json"}, filepath.Join(root, "folder", "package-lock.json")))
}

func TestConfigExclusionsDiscoveryAndErrors(t *testing.T) {
	root := t.TempDir()
	patterns, selected, err := ConfigExclusions(root, []string{"existing"}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"existing"}, patterns)
	assert.Empty(t, selected)

	configPath := filepath.Join(root, "debricked-config.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte("exclusions: [\n"), 0600))
	_, _, err = ConfigExclusions(root, nil, nil)
	require.ErrorContains(t, err, "reading exclusions from debricked config")
	require.NoError(t, os.WriteFile(configPath, []byte("exclusions: {invalid: value}\n"), 0600))
	_, _, err = ConfigExclusions(root, nil, nil)
	require.ErrorContains(t, err, "reading exclusions from debricked config")
	_, _, err = ConfigExclusions(filepath.Join(root, "missing"), nil, nil)
	require.ErrorContains(t, err, "finding debricked config")

	patterns, selected, err = ConfigExclusions(root, []string{"**/debricked-config.yaml"}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"**/debricked-config.yaml"}, patterns)
	assert.Empty(t, selected)
}

func TestConfigExclusionsUsesExistingRecursiveSelection(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "nested")
	require.NoError(t, os.Mkdir(nested, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "debricked-config.yaml"), []byte("exclusions: [root]\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(nested, "debricked-config.yaml"), []byte("exclusions: [nested]\n"), 0600))
	patterns, selected, err := ConfigExclusions(root, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(nested, "debricked-config.yaml"), selected)
	assert.Equal(t, []string{"nested"}, patterns)
}

func TestConfigExclusionsForPaths(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(first, "debricked-config.yaml"),
		[]byte("exclusions: ['**/debricked-config.yaml', '**/first/**']\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(second, "debricked-config.yaml"),
		[]byte("exclusions: ['**/second/**']\n"), 0600))

	patterns, err := ConfigExclusionsForPaths([]string{first, second}, []string{"**/vendor/**"}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"**/vendor/**", "**/debricked-config.yaml", "**/first/**", "**/second/**"}, patterns)
}

func TestConfigExclusionsFilterFoundFiles(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"excluded", "included"} {
		require.NoError(t, os.Mkdir(filepath.Join(root, dir), 0700))
		require.NoError(t, os.WriteFile(filepath.Join(root, dir, "go.mod"), []byte("module example\n"), 0600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "debricked-config.yaml"),
		[]byte("exclusions: ['**/excluded/go.mod']\n"), 0600))
	patterns, _, err := ConfigExclusions(root, nil, nil)
	require.NoError(t, err)
	format, err := NewCompiledFormat(&Format{ManifestFileRegex: `^go\.mod$`})
	require.NoError(t, err)
	finder := &Finder{}
	groups, err := finder.GetIncludedGroups([]*CompiledFormat{format}, DebrickedOptions{
		RootPath: root, Exclusions: patterns,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(root, "included", "go.mod")}, groups.GetFiles())
}

func TestDefaultExclusions(t *testing.T) {
	separator := string(os.PathSeparator)
	for _, ex := range DefaultExclusions() {
		exParts := strings.Split(ex, separator)
		assert.Greaterf(t, len(exParts), 0, "failed to assert that %s used correct separator. Proper separator %s", ex, separator)
	}
}

func TestExclusionsWithTokenEnvVariable(t *testing.T) {
	oldEnvValue := os.Getenv(debrickedExclusionEnvVar)
	err := os.Setenv(debrickedExclusionEnvVar, "*/**.lock,**/node_modules/**,*\\**.ex")

	if err != nil {
		t.Fatalf("failed to set env var %s", debrickedExclusionEnvVar)
	}

	defer func(key, value string) {
		err := os.Setenv(key, value)
		if err != nil {
			t.Fatalf("failed to reset env var %s", debrickedExclusionEnvVar)
		}
	}(debrickedExclusionEnvVar, oldEnvValue)

	gt := []string{"*/**.lock", "**/node_modules/**", "*\\**.ex"}
	exclusions := Exclusions()
	assert.Equal(t, gt, exclusions)

}

func TestExclusionsWithEmptyTokenEnvVariable(t *testing.T) {
	oldEnvValue := os.Getenv(debrickedExclusionEnvVar)
	err := os.Setenv(debrickedExclusionEnvVar, "")

	if err != nil {
		t.Fatalf("failed to set env var %s", debrickedExclusionEnvVar)
	}

	defer func(key, value string) {
		err := os.Setenv(key, value)
		if err != nil {
			t.Fatalf("failed to reset env var %s", debrickedExclusionEnvVar)
		}
	}(debrickedExclusionEnvVar, oldEnvValue)

	gt := []string{
		"**/node_modules/**",
		"**/vendor/**",
		"**/.git/**",
		"**/obj/**",
		"**/bower_components/**",
		"**/.vscode-test/**",
		"**/.build/**",
		"**/.debricked/sanitized/**",
	}
	defaultExclusions := Exclusions()
	assert.Equal(t, gt, defaultExclusions)
}

func TestSanitizedOutputIsExcludedButRestOfDebrickedDirIsNot(t *testing.T) {
	exclusions := DefaultExclusions()

	assert.True(t, Excluded(exclusions, []string{}, ".debricked/sanitized/yarn.lock"))
	assert.True(t, Excluded(exclusions, []string{}, "project/.debricked/sanitized/a/package.json"))
	assert.False(t, Excluded(exclusions, []string{}, ".debricked/yarn.lock"))
	assert.False(t, Excluded(exclusions, []string{}, "project/yarn.lock"))
}

func TestExclude(t *testing.T) {
	var files []string
	_ = filepath.Walk(".",
		func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			files = append(files, path)

			return nil
		})

	cases := []struct {
		name               string
		exclusions         []string
		expectedExclusions []string
	}{
		{
			name:               "NoExclusions",
			exclusions:         []string{},
			expectedExclusions: []string{},
		},
		{
			name:               "InvalidFileExclusion",
			exclusions:         []string{"composer.json"},
			expectedExclusions: []string{},
		},
		{
			name:               "FileExclusionWithDoublestar",
			exclusions:         []string{"**/composer.json"},
			expectedExclusions: []string{"composer.json", "composer.json"}, // Two composer.json files in testdata folder
		},
		{
			name:               "DirectoryExclusion",
			exclusions:         []string{"*/composer/*"},
			expectedExclusions: []string{"composer.json", "composer.lock"},
		},
		{
			name:               "DirectoryExclusionWithRelPath",
			exclusions:         []string{"testdata/go/*"},
			expectedExclusions: []string{"go.mod"},
		},
		{
			name:               "ExtensionExclusionWithWildcardAndDoublestar",
			exclusions:         []string{"**/*.mod"},
			expectedExclusions: []string{"go.mod", "go.mod"}, // Two go.mod files in testdata folder
		},
		{
			name:               "DirectoryExclusionWithDoublestar",
			exclusions:         []string{"**/yarn/**"},
			expectedExclusions: []string{"yarn", "yarn.lock"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var excludedFiles []string
			for _, file := range files {
				if Excluded(c.exclusions, []string{}, file) {
					excludedFiles = append(excludedFiles, file)
				}
			}

			assert.Equal(t, len(c.expectedExclusions), len(excludedFiles), "failed to assert that the same number of files were ignored")

			for _, file := range excludedFiles {
				baseName := filepath.Base(file)
				asserted := false
				for _, expectedExcludedFile := range c.expectedExclusions {
					if baseName == expectedExcludedFile {
						asserted = true

						break
					}
				}

				assert.Truef(t, asserted, "%s ignored when it should pass", file)
			}
		})
	}
}

func TestExcluded(t *testing.T) {
	cases := []struct {
		name       string
		exclusions []string
		inclusions []string
		path       string
		expected   bool
	}{
		{
			name:       "NodeModules",
			exclusions: []string{"**/node_modules/**"},
			inclusions: []string{},
			path:       "node_modules/package.json",
			expected:   true,
		},
		{
			name:       "Inclusions",
			exclusions: []string{"**/node_modules/**"},
			inclusions: []string{"**/package.json"},
			path:       "node_modules/package.json",
			expected:   false,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.expected, Excluded(c.exclusions, c.inclusions, c.path))
		})
	}

}
