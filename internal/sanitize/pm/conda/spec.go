package conda

import (
	"regexp"
	"strings"

	"github.com/debricked/cli/internal/sanitize/pm/util"
)

var (
	// packageNameRegex is the name pattern the backend uses for MatchSpecs, pip requirements and lock entries.
	packageNameRegex = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	specNameRegex    = regexp.MustCompile(`^([A-Za-z0-9_.-]+)(.*)$`)
	// condaConstraintRegex rejects brackets, which can hold url= or other private keys.
	condaConstraintRegex = regexp.MustCompile(`^[\s\w.*+<>=!~,|-]*$`)
	pipConstraintRegex   = regexp.MustCompile(`^(?:\[[\w.,-]+\])?[\s\w.*+<>=!~,-]*$`)

	publicChannels = map[string]bool{
		"conda-forge": true, "defaults": true, "anaconda": true, "main": true, "r": true,
		"msys2": true, "free": true, "bioconda": true, "pytorch": true, "nvidia": true,
		"pkgs/main": true, "pkgs/r": true, "pkgs/msys2": true, "pkgs/free": true,
	}
)

// splitSpec returns the package name and what follows it, or false when the spec has no name the
// backend would read.
func splitSpec(spec string) (string, string, bool) {
	matches := specNameRegex.FindStringSubmatch(strings.TrimSpace(spec))
	if matches == nil {
		return "", "", false
	}
	name, rest := matches[1], matches[2]
	// A leading dash is a pip option, such as -e or --index-url, not a package.
	if strings.HasPrefix(name, "-") || (rest != "" && !strings.ContainsAny(rest[:1], " \t<>=!~[")) {
		return "", "", false
	}

	return name, rest, true
}

// maskChannel keeps public channel names and gives any other channel a project placeholder.
func maskChannel(channel string, context *util.FileContext) string {
	if publicChannels[channel] {
		return channel
	}

	return context.ProjectPlaceholder(channel)
}
