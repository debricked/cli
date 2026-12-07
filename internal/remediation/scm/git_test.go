package scm

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = dir
	command.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	output, err := command.CombinedOutput()
	require.NoError(t, err, string(output))

	return strings.TrimSpace(string(output))
}

// newRepository creates a repository with one commit on main and a bare repository as origin.
func newRepository(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	work := filepath.Join(root, "work")
	gitIn(t, root, "init", "-q", "--bare", "-b", "main", remote)
	gitIn(t, root, "init", "-q", "-b", "main", work)
	require.NoError(t, os.WriteFile(filepath.Join(work, "package.json"), []byte("{}\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(work, "other.txt"), []byte("a\n"), 0600))
	gitIn(t, work, "add", ".")
	gitIn(t, work, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "init")
	gitIn(t, work, "remote", "add", "origin", remote)

	return work, remote
}

func TestCommitAndPushBranch(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	work, remote := newRepository(t)
	ctx := context.Background()
	git := Git{Dir: work}

	branch, err := git.CurrentBranch(ctx)
	require.NoError(t, err)
	assert.Equal(t, "main", branch)

	require.NoError(t, os.WriteFile(filepath.Join(work, "package.json"), []byte("{\"a\":1}\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(work, "other.txt"), []byte("unrelated change\n"), 0600))
	require.NoError(t, git.CreateBranch(ctx, "debricked-fix-bulk_fix-abc"))
	require.NoError(t, git.Commit(ctx, []string{"package.json"}, "Bulk fix vulnerabilities", ""))
	require.NoError(t, git.Push(ctx, "origin", "debricked-fix-bulk_fix-abc", "Authorization: Basic eDp5"))
	require.NoError(t, git.Restore(ctx, []string{"other.txt"}))
	require.NoError(t, git.Checkout(ctx, "main"))

	assert.Equal(t, "Debricked <noreply@debricked.com>|Bulk fix vulnerabilities",
		gitIn(t, remote, "log", "-1", "--format=%an <%ae>|%s", "debricked-fix-bulk_fix-abc"))
	assert.Equal(t, "package.json", gitIn(t, remote, "show", "--name-only", "--format=", "debricked-fix-bulk_fix-abc"),
		"only the given files are committed")
	content, _ := os.ReadFile(filepath.Join(work, "package.json"))
	assert.Equal(t, "{}\n", string(content), "the original branch is unchanged")
}

func TestDetachedHead(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	work, _ := newRepository(t)
	gitIn(t, work, "checkout", "-q", "--detach")

	branch, err := Git{Dir: work}.CurrentBranch(context.Background())

	assert.NoError(t, err)
	assert.Equal(t, "", branch)
}

func TestPushErrorsNeverContainTheToken(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	work, _ := newRepository(t)
	gitIn(t, work, "remote", "set-url", "origin", "http://127.0.0.1:1/org/web.git")

	err := Git{Dir: work, Secrets: []string{"scm-secret"}}.Push(context.Background(), "origin", "b", "Authorization: Basic c2NtLXNlY3JldA==")

	assert.ErrorIs(t, err, ErrGit)
	assert.ErrorContains(t, err, "git push")
	assert.NotContains(t, err.Error(), "c2NtLXNlY3JldA==")
	assert.NotContains(t, err.Error(), "scm-secret")
}

func TestPushHeaderOverridesURLSpecificHeaderAndKeepsEnvConfig(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	work, _ := newRepository(t)
	// What actions/checkout persists.
	gitIn(t, work, "config", "http.https://github.com/.extraheader", "AUTHORIZATION: basic checkout-token")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "safe.directory")
	t.Setenv("GIT_CONFIG_VALUE_0", "/ci/work")

	env := Git{Dir: work}.authHeaderEnv(context.Background(), "Authorization: Basic ours")

	command := exec.Command("git", "config", "--get-urlmatch", "http.extraheader", "https://github.com/org/web.git")
	command.Dir = work
	command.Env = append(os.Environ(), env...)
	output, err := command.Output()
	require.NoError(t, err)
	assert.Equal(t, "Authorization: Basic ours", strings.TrimSpace(string(output)))

	command = exec.Command("git", "config", "--get", "safe.directory")
	command.Dir = work
	command.Env = append(os.Environ(), env...)
	output, err = command.Output()
	require.NoError(t, err)
	assert.Equal(t, "/ci/work", strings.TrimSpace(string(output)))
}

func TestHeadIsAncestorOf(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	work, _ := newRepository(t)
	gitIn(t, work, "branch", "develop")
	gitIn(t, work, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "main only")
	git := Git{Dir: work}
	ctx := context.Background()

	found, ancestor, err := git.HeadIsAncestorOf(ctx, "refs/heads/develop")
	assert.NoError(t, err)
	assert.True(t, found)
	assert.False(t, ancestor, "main is ahead of develop")

	found, ancestor, err = git.HeadIsAncestorOf(ctx, "refs/heads/main")
	assert.NoError(t, err)
	assert.True(t, found && ancestor)

	found, _, err = git.HeadIsAncestorOf(ctx, "refs/remotes/origin/develop")
	assert.NoError(t, err)
	assert.False(t, found)
}

func TestInvalidAuthor(t *testing.T) {
	err := Git{Dir: t.TempDir()}.Commit(context.Background(), []string{"a"}, "m", "no email")

	assert.ErrorContains(t, err, "invalid commit author")
}

func TestSubcommand(t *testing.T) {
	assert.Equal(t, "commit", subcommand([]string{"-c", "user.name=x", "commit", "-m"}))
	assert.Equal(t, "push", subcommand([]string{"push"}))
}
