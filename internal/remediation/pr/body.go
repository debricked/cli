package pr

import (
	"fmt"
	"sort"
	"strings"

	"github.com/debricked/cli/internal/remediation"
)

// Reminder ends every pull request description, as it does for the pull requests the Debricked
// service opens.
const Reminder = ":pushpin: **Remember!** Check the changes to ensure they don't introduce any " +
	"[breaking changes](https://en.wiktionary.org/wiki/breaking_change)."

// Body is the pull request description: the fixes and the changed files. It is the same for the
// same fixes, so a rerun does not update the pull request needlessly.
func Body(title string, targets []remediation.Target, changes []remediation.FileChange) string {
	var body strings.Builder
	body.WriteString("# " + title + "\n\n")
	body.WriteString("This pull request was opened by the Debricked CLI (`debricked remediate`). ")
	body.WriteString("It updates the vulnerable dependencies below to the closest safe version.\n\n")

	rows := make([]string, 0, len(targets))
	for _, target := range targets {
		recommendation := target.Recommendation
		vulnerability := recommendation.CVE
		if vulnerability == "" {
			vulnerability = recommendation.VulnerabilityID
		}
		rows = append(rows, fmt.Sprintf(
			"| %s | %s | %s | %s | %s |",
			cell(recommendation.Package),
			cell(recommendation.CurrentVersion),
			cell(recommendation.FixedVersion),
			cell(vulnerability),
			cell(recommendation.Severity),
		))
	}
	sort.Strings(rows)
	body.WriteString("| Package | From | To | Vulnerability | Severity |\n")
	body.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, row := range rows {
		body.WriteString(row + "\n")
	}

	paths := make([]string, 0, len(changes))
	for _, change := range changes {
		paths = append(paths, change.Path)
	}
	sort.Strings(paths)
	body.WriteString("\n**Changed files**\n\n")
	for _, path := range paths {
		body.WriteString("- `" + path + "`\n")
	}

	body.WriteString("\n" + Reminder + "\n")

	return body.String()
}

func cell(value string) string {
	if value == "" {
		return "-"
	}

	return strings.ReplaceAll(strings.ReplaceAll(value, "|", `\|`), "\n", " ")
}
