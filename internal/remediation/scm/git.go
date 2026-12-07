// Package scm commits the remediated files to a branch and pushes it, using the system git binary
// so that the user's git configuration, credential helpers and SSH keys keep working.
package scm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/debricked/cli/internal/remediation/scm/provider"
)

const DefaultAuthor = "Debricked <noreply@debricked.com>"

var (
	ErrGit       = errors.New("git command failed")
	authorFormat = regexp.MustCompile(`^\s*(.+?)\s*<([^<>]+)>\s*$`)
)

type IGit interface {
	// CurrentBranch is the checked out branch, or "" if HEAD is detached.
	CurrentBranch(ctx context.Context) (string, error)
	// Head is the hash of the checked out commit.
	Head(ctx context.Context) (string, error)
	RemoteURL(ctx context.Context, remote string) (string, error)
	// HeadIsAncestorOf tells if ref exists, and if so whether HEAD is ref or one of its ancestors.
	HeadIsAncestorOf(ctx context.Context, ref string) (found bool, ancestor bool, err error)
	// CreateBranch creates (or resets) the branch at HEAD and checks it out, keeping changes in the
	// working tree.
	CreateBranch(ctx context.Context, branch string) error
	// Commit commits only the given files.
	Commit(ctx context.Context, files []string, message string, author string) error
	// Push force-pushes the branch. authHeader, if set, is sent as an HTTP header, which is how the
	// SCM token is passed without writing it to argv, the remote URL or the git configuration.
	Push(ctx context.Context, remote string, branch string, authHeader string) error
	Checkout(ctx context.Context, ref string) error
	// Restore discards changes to the given files.
	Restore(ctx context.Context, files []string) error
	DeleteBranch(ctx context.Context, branch string) error
}

// Git runs the system git binary in a repository.
type Git struct {
	Dir string
	// Secrets are removed from every error message.
	Secrets []string
}

func (g Git) CurrentBranch(ctx context.Context) (string, error) {
	output, err := g.run(ctx, nil, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		// symbolic-ref fails when HEAD is detached.
		if _, headErr := g.Head(ctx); headErr == nil {
			return "", nil
		}

		return "", err
	}

	return output, nil
}

func (g Git) Head(ctx context.Context) (string, error) {
	return g.run(ctx, nil, "rev-parse", "HEAD")
}

func (g Git) RemoteURL(ctx context.Context, remote string) (string, error) {
	return g.run(ctx, nil, "remote", "get-url", remote)
}

func (g Git) HeadIsAncestorOf(ctx context.Context, ref string) (bool, bool, error) {
	if _, err := g.run(ctx, nil, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
		return false, false, nil
	}
	_, err := g.run(ctx, nil, "merge-base", "--is-ancestor", "HEAD", ref)
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return true, true, nil
	case errors.As(err, &exitErr) && exitErr.ExitCode() == 1:
		return true, false, nil
	}

	return true, false, err
}

func (g Git) CreateBranch(ctx context.Context, branch string) error {
	_, err := g.run(ctx, nil, "checkout", "-B", branch)

	return err
}

func (g Git) Commit(ctx context.Context, files []string, message string, author string) error {
	if author == "" {
		author = DefaultAuthor
	}
	matches := authorFormat.FindStringSubmatch(author)
	if matches == nil {
		return fmt.Errorf("invalid commit author %q. Use the form \"Name <email>\"", author)
	}
	name, email := matches[1], matches[2]

	if _, err := g.run(ctx, nil, append([]string{"add", "--"}, files...)...); err != nil {
		return err
	}
	// The committer is set as well, as CI runners often have no git identity.
	_, err := g.run(
		ctx,
		nil,
		append([]string{
			"-c", "user.name=" + name,
			"-c", "user.email=" + email,
			"commit", "--no-verify", "--author", name + " <" + email + ">", "-m", message, "--",
		}, files...)...,
	)

	return err
}

func (g Git) Push(ctx context.Context, remote string, branch string, authHeader string) error {
	var env []string
	if authHeader != "" {
		env = g.authHeaderEnv(ctx, authHeader)
	}
	_, err := g.run(ctx, env, "push", "--force", "--no-verify", remote, "HEAD:refs/heads/"+branch)

	return err
}

// authHeaderEnv makes authHeader the only extra HTTP header git sends. Git only uses the headers
// of the most specific matching http.<url>.extraHeader, such as the one actions/checkout persists,
// so each configured key is overridden, not only http.extraHeader. An empty value clears the
// headers set before it. Entries already in the environment, such as safe.directory, are kept.
func (g Git) authHeaderEnv(ctx context.Context, authHeader string) []string {
	keys := []string{"http.extraHeader"}
	// git config exits with 1 when no key matches.
	if output, err := g.run(ctx, nil, "config", "--name-only", "--get-regexp", `^http\..+\.extraheader$`); err == nil && output != "" {
		keys = append(keys, strings.Split(output, "\n")...)
	}

	index, _ := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	env := []string{}
	seen := map[string]bool{}
	for _, key := range keys {
		if seen[key] {
			continue
		}
		seen[key] = true
		env = append(env,
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", index, key),
			fmt.Sprintf("GIT_CONFIG_VALUE_%d=", index),
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", index+1, key),
			fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", index+1, authHeader),
		)
		index += 2
	}

	return append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(index))
}

func (g Git) Checkout(ctx context.Context, ref string) error {
	_, err := g.run(ctx, nil, "checkout", ref)

	return err
}

func (g Git) Restore(ctx context.Context, files []string) error {
	if len(files) == 0 {
		return nil
	}
	_, err := g.run(ctx, nil, append([]string{"checkout", "HEAD", "--"}, files...)...)

	return err
}

func (g Git) DeleteBranch(ctx context.Context, branch string) error {
	_, err := g.run(ctx, nil, "branch", "-D", branch)

	return err
}

func (g Git) run(ctx context.Context, env []string, args ...string) (string, error) {
	command := exec.CommandContext(ctx, "git", args...)
	command.Dir = g.Dir
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	command.Env = append(command.Env, env...)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr

	if err := command.Run(); err != nil {
		secrets := append([]string{}, g.Secrets...)
		for _, value := range env {
			if strings.HasPrefix(value, "GIT_CONFIG_VALUE_") {
				secrets = append(secrets, value[strings.Index(value, "=")+1:])
			}
		}

		return "", fmt.Errorf(
			"%w: git %s: %s (%w)",
			ErrGit,
			subcommand(args),
			provider.Redact(strings.Join(strings.Fields(stderr.String()), " "), secrets...),
			err,
		)
	}

	return strings.TrimSpace(stdout.String()), nil
}

// subcommand is the git subcommand in args, skipping "-c key=value" options.
func subcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == "-c" {
			i++

			continue
		}

		return args[i]
	}

	return ""
}
