package file

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"gopkg.in/yaml.v3"
)

const debrickedExclusionEnvVar = "DEBRICKED_EXCLUSIONS"

// SanitizedOutputExclusion matches the copies written by `debricked sanitize`. They must not be
// picked up as dependency files. Other content in .debricked is not excluded.
const SanitizedOutputExclusion = "**/.debricked/sanitized/**"

type DefaultExclusionList struct {
	Directories []string
}

var defaultExclusions = DefaultExclusionList{
	Directories: []string{
		"node_modules",
		"vendor",
		".git",
		"obj",              // nuget
		"bower_components", // bower
		".vscode-test",     // excluding testing framework
		".build",           // swiftpm checkouts and build artifacts
	},
}

func DefaultExclusions() []string {
	var exclusions []string
	for _, excluded_dir := range defaultExclusions.Directories {
		exclusions = append(exclusions, "**/"+excluded_dir+"/**")
	}

	return append(exclusions, SanitizedOutputExclusion)
}

func Exclusions() []string {
	values := DefaultExclusions()

	envValue := os.Getenv(debrickedExclusionEnvVar)
	if envValue != "" {
		values = strings.Split(envValue, ",")
	}

	return values
}

// ConfigExclusions appends the selected configuration's patterns to existing exclusions.
func ConfigExclusions(rootPath string, exclusions, inclusions []string) ([]string, string, error) {
	configPath, err := findConfigPath(rootPath, exclusions, inclusions)
	if err != nil {
		return nil, "", fmt.Errorf("finding debricked config: %w", err)
	}
	if configPath == "" {
		return exclusions, "", nil
	}

	data, err := os.ReadFile(filepath.Clean(configPath)) // #nosec G304 -- configPath is selected by the CLI's config discovery
	if err != nil {
		return nil, "", fmt.Errorf("reading debricked config %q: %w", configPath, err)
	}
	var config struct {
		Exclusions []string `yaml:"exclusions"`
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, "", fmt.Errorf("reading exclusions from debricked config %q: %w", configPath, err)
	}

	combined := append([]string(nil), exclusions...)
	combined = append(combined, config.Exclusions...)

	return combined, configPath, nil
}

// ConfigExclusionsForPaths combines the selected configuration from each path.
func ConfigExclusionsForPaths(paths, exclusions, inclusions []string) ([]string, error) {
	combined := append([]string(nil), exclusions...)
	for _, path := range paths {
		patterns, _, err := ConfigExclusions(path, exclusions, inclusions)
		if err != nil {
			return nil, err
		}
		combined = append(combined, patterns[len(exclusions):]...)
	}

	return combined, nil
}

func Excluded(exclusions []string, inclusions []string, path string) bool {
	path = filepath.ToSlash(path)
	for _, inclusion := range inclusions {
		matched, _ := doublestar.Match(inclusion, path)
		if matched {
			return false
		}
	}
	for _, exclusion := range exclusions {
		matched, _ := doublestar.Match(exclusion, path)
		if matched {
			return true
		}
	}

	return false
}
