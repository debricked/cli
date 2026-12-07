package pr

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/debricked/cli/internal/remediation"
	"github.com/debricked/cli/internal/remediation/scm/provider"
	"github.com/stretchr/testify/assert"
)

// fakeProvider keeps pull requests in memory and records what was done to them.
type fakeProvider struct {
	prs       []provider.PR
	created   []provider.PR
	updated   []int
	closed    []int
	listErr   error
	closeErr  error
	createErr error
	nextID    int
}

func (f *fakeProvider) Name() string { return "fake" }

func (f *fakeProvider) ListOpen(_ context.Context, base string) ([]provider.PR, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	open := []provider.PR{}
	for _, pr := range f.prs {
		if pr.State == "open" && pr.BaseRef == base {
			open = append(open, pr)
		}
	}

	return open, nil
}

func (f *fakeProvider) Create(_ context.Context, head, base, title, body string) (provider.PR, error) {
	if f.createErr != nil {
		return provider.PR{}, f.createErr
	}
	f.nextID++
	pr := provider.PR{Number: 100 + f.nextID, HeadRef: head, BaseRef: base, Title: title, Body: body, State: "open", URL: fmt.Sprintf("https://scm/pr/%d", 100+f.nextID)}
	f.prs = append(f.prs, pr)
	f.created = append(f.created, pr)

	return pr, nil
}

func (f *fakeProvider) Update(_ context.Context, number int, title, body string) error {
	f.updated = append(f.updated, number)
	for i := range f.prs {
		if f.prs[i].Number == number {
			f.prs[i].Title, f.prs[i].Body = title, body
		}
	}

	return nil
}

func (f *fakeProvider) Close(_ context.Context, number int) error {
	if f.closeErr != nil {
		return f.closeErr
	}
	f.closed = append(f.closed, number)
	for i := range f.prs {
		if f.prs[i].Number == number {
			f.prs[i].State = "closed"
		}
	}

	return nil
}

func (f *fakeProvider) GitAuthHeader() string { return "Authorization: Basic fake" }

func (f *fakeProvider) Token() string { return "env-token" }

func openPR(number int, head string, base string, title string, body string) provider.PR {
	return provider.PR{Number: number, HeadRef: head, BaseRef: base, Title: title, Body: body, State: "open", URL: fmt.Sprintf("https://scm/pr/%d", number)}
}

func TestReconcileCreates(t *testing.T) {
	fake := &fakeProvider{}
	meta := CveMeta("CVE-2021-23337", scannedCommit)

	outcome, err := Reconcile(context.Background(), fake, "main", meta, "body")

	assert.NoError(t, err)
	assert.Equal(t, remediation.PullRequestCreated, outcome.Action)
	assert.Equal(t, []provider.PR{{Number: 101, HeadRef: meta.Branch, BaseRef: "main", Title: meta.Title, Body: "body", State: "open", URL: "https://scm/pr/101"}}, fake.created)
	assert.Empty(t, outcome.Closed)
}

func TestReconcileSameBranchUnchanged(t *testing.T) {
	meta := BulkMeta(scannedCommit)
	fake := &fakeProvider{prs: []provider.PR{openPR(5, meta.Branch, "main", meta.Title, "body")}}

	outcome, err := Reconcile(context.Background(), fake, "main", meta, "body")

	assert.NoError(t, err)
	assert.Equal(t, remediation.PullRequestUnchanged, outcome.Action)
	assert.Equal(t, "https://scm/pr/5", outcome.PR.URL)
	assert.Empty(t, fake.created)
	assert.Empty(t, fake.updated)
}

func TestReconcileSameBranchUpdated(t *testing.T) {
	meta := BulkMeta(scannedCommit)
	fake := &fakeProvider{prs: []provider.PR{openPR(5, meta.Branch, "main", "old title", "old body")}}

	outcome, err := Reconcile(context.Background(), fake, "main", meta, "body")

	assert.NoError(t, err)
	assert.Equal(t, remediation.PullRequestUpdated, outcome.Action)
	assert.Equal(t, []int{5}, fake.updated)
	assert.Empty(t, fake.created)
}

func TestReconcileReplacesOlderCommit(t *testing.T) {
	meta := CveMeta("CVE-2021-23337", scannedCommit)
	fake := &fakeProvider{prs: []provider.PR{
		openPR(3, "debricked-fix-CVE_2021_23337-0000000000000000", "main", meta.Title, "body"),
		openPR(4, "debricked-fix-CVE_2021_23337-1111111111111111", "main", meta.Title, "body"),
	}}

	outcome, err := Reconcile(context.Background(), fake, "main", meta, "body")

	assert.NoError(t, err)
	assert.Equal(t, remediation.PullRequestCreated, outcome.Action)
	assert.Equal(t, []int{3, 4}, fake.closed)
	assert.Equal(t, []string{"https://scm/pr/3", "https://scm/pr/4"}, outcome.Closed)
}

func TestReconcileLeavesOtherFixesAlone(t *testing.T) {
	meta := CveMeta("CVE-2021-2333", scannedCommit)
	fake := &fakeProvider{prs: []provider.PR{
		openPR(1, "debricked-fix-CVE_2021_23337-0000000000000000", "main", "x", "y"), // another CVE that shares the start of the ID
		openPR(2, "debricked-fix-bulk_fix-0000000000000000", "main", "x", "y"),
		openPR(3, "feature/login", "main", "x", "y"),
		openPR(4, "debricked-fix-CVE_2021_2333-0000000000000000", "release", "x", "y"), // another base branch
	}}

	outcome, err := Reconcile(context.Background(), fake, "main", meta, "body")

	assert.NoError(t, err)
	assert.Equal(t, remediation.PullRequestCreated, outcome.Action)
	assert.Empty(t, fake.closed)
}

func TestReconcileReplacesAndKeepsCurrent(t *testing.T) {
	meta := BulkMeta(scannedCommit)
	fake := &fakeProvider{prs: []provider.PR{
		openPR(1, "debricked-fix-bulk_fix-0000000000000000", "main", meta.Title, "body"),
		openPR(2, meta.Branch, "main", meta.Title, "body"),
	}}

	outcome, err := Reconcile(context.Background(), fake, "main", meta, "body")

	assert.NoError(t, err)
	assert.Equal(t, remediation.PullRequestUnchanged, outcome.Action)
	assert.Equal(t, []int{1}, fake.closed)
	assert.Equal(t, "https://scm/pr/2", outcome.PR.URL)
}

// limitedProvider stores bodies cut to 4 characters, as Azure DevOps does with long ones.
type limitedProvider struct{ *fakeProvider }

func (limitedProvider) FitBody(body string) string { return body[:4] }

func TestReconcileComparesTheFittedBody(t *testing.T) {
	meta := BulkMeta(scannedCommit)
	fake := limitedProvider{&fakeProvider{prs: []provider.PR{openPR(5, meta.Branch, "main", meta.Title, "body")}}}

	outcome, err := Reconcile(context.Background(), fake, "main", meta, "body that is too long")

	assert.NoError(t, err)
	assert.Equal(t, remediation.PullRequestUnchanged, outcome.Action)
	assert.Empty(t, fake.updated)
}

func TestReconcileErrors(t *testing.T) {
	meta := BulkMeta(scannedCommit)
	listErr := errors.New("list failed")
	_, err := Reconcile(context.Background(), &fakeProvider{listErr: listErr}, "main", meta, "body")
	assert.ErrorIs(t, err, listErr)

	closeErr := errors.New("close failed")
	fake := &fakeProvider{closeErr: closeErr, prs: []provider.PR{openPR(1, "debricked-fix-bulk_fix-0", "main", "", "")}}
	outcome, err := Reconcile(context.Background(), fake, "main", meta, "body")
	assert.ErrorIs(t, err, closeErr)
	assert.Len(t, fake.created, 1, "the new pull request is opened before the replaced one is closed")
	assert.Equal(t, "https://scm/pr/101", outcome.PR.URL)

	createErr := errors.New("rate limited")
	fake = &fakeProvider{createErr: createErr, prs: []provider.PR{openPR(1, "debricked-fix-bulk_fix-0", "main", "", "")}}
	_, err = Reconcile(context.Background(), fake, "main", meta, "body")
	assert.ErrorIs(t, err, createErr)
	assert.Empty(t, fake.closed, "the replaced pull request stays open when the new one cannot be opened")
}
