// Package pr turns a remediation into a pull request. Branch names, commit messages, titles and
// the rules for replacing an existing pull request match the ones the Debricked service uses for
// the pull requests it opens, so a pull request opened by either one is treated as the same fix.
package pr

import (
	"regexp"
	"strings"
)

const (
	// BranchNamePrefix starts every fix branch.
	BranchNamePrefix = "debricked-fix-"
	// BulkIdentifier names the branch of a pull request that fixes several vulnerabilities.
	BulkIdentifier = "bulk_fix"
	// BulkTitle is the title of a bulk pull request.
	BulkTitle = "Bulk vulnerability fix - Lockfile fix"
	// BulkCommitMessage is the commit message of a bulk pull request.
	BulkCommitMessage = "Bulk fix vulnerabilities"
	// commitHashLength is how much of the scanned commit hash the branch name keeps.
	commitHashLength = 16
	enDash           = "–"
)

// unsafeRefCharacters are characters that are not allowed, or not wanted, in a branch name.
var unsafeRefCharacters = regexp.MustCompile(`[^A-Za-z0-9_]`)

// Meta names the branch, commit and pull request of a fix.
type Meta struct {
	// Identifier is the fix's part of the branch name: a CVE ID such as CVE_2021_23337, or bulk_fix.
	Identifier string
	// BranchPrefix is shared by every pull request for the same fix, whatever commit it is based on.
	BranchPrefix  string
	Branch        string
	CommitMessage string
	Title         string
}

// CveMeta names a pull request that fixes a single vulnerability. vulnerability is a CVE ID, or
// another vulnerability ID if it has no CVE. commitHash is the scanned commit the fix is based on.
func CveMeta(vulnerability string, commitHash string) Meta {
	identifier := branchSafe(strings.ReplaceAll(vulnerability, "-", "_"))
	commitMessage := "Fix " + strings.ReplaceAll(vulnerability, "-", enDash)

	return newMeta(identifier, commitHash, commitMessage, commitMessage)
}

// BulkMeta names a pull request that fixes every vulnerability found in one run.
func BulkMeta(commitHash string) Meta {
	return newMeta(BulkIdentifier, commitHash, BulkCommitMessage, BulkTitle)
}

func newMeta(identifier string, commitHash string, commitMessage string, title string) Meta {
	prefix := BranchNamePrefix + identifier + "-"
	hash := branchSafe(commitHash)
	if len(hash) > commitHashLength {
		hash = hash[:commitHashLength]
	}

	return Meta{
		Identifier:    identifier,
		BranchPrefix:  prefix,
		Branch:        prefix + hash,
		CommitMessage: commitMessage,
		Title:         title,
	}
}

func branchSafe(value string) string {
	return unsafeRefCharacters.ReplaceAllString(value, "_")
}
