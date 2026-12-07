package pr

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

const scannedCommit = "1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b"

func TestCveMeta(t *testing.T) {
	meta := CveMeta("CVE-2021-23337", scannedCommit)

	assert.Equal(t, Meta{
		Identifier:    "CVE_2021_23337",
		BranchPrefix:  "debricked-fix-CVE_2021_23337-",
		Branch:        "debricked-fix-CVE_2021_23337-1a2b3c4d5e6f7a8b",
		CommitMessage: "Fix CVE–2021–23337",
		Title:         "Fix CVE–2021–23337",
	}, meta)
}

func TestBulkMeta(t *testing.T) {
	meta := BulkMeta(scannedCommit)

	assert.Equal(t, Meta{
		Identifier:    "bulk_fix",
		BranchPrefix:  "debricked-fix-bulk_fix-",
		Branch:        "debricked-fix-bulk_fix-1a2b3c4d5e6f7a8b",
		CommitMessage: "Bulk fix vulnerabilities",
		Title:         "Bulk vulnerability fix - Lockfile fix",
	}, meta)
}

func TestMetaShortCommit(t *testing.T) {
	assert.Equal(t, "debricked-fix-bulk_fix-abc123", BulkMeta("abc123").Branch)
}

func TestCveMetaWithoutCve(t *testing.T) {
	meta := CveMeta("GHSA-35jh-r3h4-6jhm", scannedCommit)

	assert.Equal(t, "debricked-fix-GHSA_35jh_r3h4_6jhm-1a2b3c4d5e6f7a8b", meta.Branch)
	assert.Equal(t, "Fix GHSA–35jh–r3h4–6jhm", meta.Title)
}

func TestMetaIsBranchSafe(t *testing.T) {
	meta := CveMeta("weird id/..~^:", "head~1 ^")

	assert.Equal(t, "debricked-fix-weird_id______-head_1__", meta.Branch)
}
