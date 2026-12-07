package pr

import (
	"testing"

	"github.com/debricked/cli/internal/remediation"
	"github.com/debricked/cli/internal/remediation/source"
	"github.com/stretchr/testify/assert"
)

func TestBody(t *testing.T) {
	targets := []remediation.Target{
		{Recommendation: source.Recommendation{Package: "mime", CurrentVersion: "1.3.4", FixedVersion: "1.4.1", CVE: "CVE-2017-16138", Severity: "high"}},
		{Recommendation: source.Recommendation{Package: "lodash", CurrentVersion: "3.10.1", FixedVersion: "4.17.11", VulnerabilityID: "42"}},
	}
	changes := []remediation.FileChange{{Path: "web/package.json", Content: "secret"}, {Path: "web/package-lock.json"}}

	body := Body("Bulk vulnerability fix - Lockfile fix", targets, changes)

	assert.Equal(t, `# Bulk vulnerability fix - Lockfile fix

This pull request was opened by the Debricked CLI (`+"`debricked remediate`"+`). It updates the vulnerable dependencies below to the closest safe version.

| Package | From | To | Vulnerability | Severity |
| --- | --- | --- | --- | --- |
| lodash | 3.10.1 | 4.17.11 | 42 | - |
| mime | 1.3.4 | 1.4.1 | CVE-2017-16138 | high |

**Changed files**

- `+"`web/package-lock.json`"+`
- `+"`web/package.json`"+`

:pushpin: **Remember!** Check the changes to ensure they don't introduce any [breaking changes](https://en.wiktionary.org/wiki/breaking_change).
`, body)
	assert.NotContains(t, body, "secret")
}

func TestBodyIsStable(t *testing.T) {
	a := []remediation.Target{{Recommendation: source.Recommendation{Package: "a"}}, {Recommendation: source.Recommendation{Package: "b"}}}
	b := []remediation.Target{a[1], a[0]}

	assert.Equal(t, Body("t", a, nil), Body("t", b, nil))
}

func TestBodyEscapesCells(t *testing.T) {
	body := Body("t", []remediation.Target{{Recommendation: source.Recommendation{Package: "a|b\nc"}}}, nil)

	assert.Contains(t, body, `| a\|b c |`)
}
