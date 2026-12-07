package remediate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/debricked/cli/internal/cmd/cmderror"
	"github.com/debricked/cli/internal/file"
	"github.com/debricked/cli/internal/remediation"
	"github.com/debricked/cli/internal/remediation/pr"
	"github.com/debricked/cli/internal/remediation/scm/provider"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

const (
	RepositoryFlag    = "repository"
	CommitFlag        = "commit"
	VulnerabilityFlag = "vulnerability"
	PackageFlag       = "package"
	ExclusionFlag     = "exclusion"
	InclusionFlag     = "inclusion"
	DryRunFlag        = "dry-run"
	JsonFlag          = "json"
	SourceFileFlag    = "remediation-source-file"
	TimeoutFlag       = "timeout"
	CreatePrFlag      = "create-pr"
	PrModeFlag        = "pr-mode"
	BaseBranchFlag    = "base-branch"
	ScmProviderFlag   = "scm-provider"
	ScmApiUrlFlag     = "scm-api-url"
	ScmTokenFlag      = "scm-token"
	CommitAuthorFlag  = "commit-author"

	DefaultTimeoutSeconds = 600

	FailureExitCode           = 1
	NoRemediationExitCode     = 2
	ApplyFailedExitCode       = 3
	ValidationFailedExitCode  = 4
	PullRequestFailedExitCode = 5
)

var (
	repositoryName  string
	commitName      string
	vulnerabilities []string
	packages        []string
	exclusions      = file.Exclusions()
	inclusions      []string
	dryRun          bool
	jsonPrint       bool
	sourceFile      string
	timeoutSeconds  int
	createPr        bool
	prMode          string
	baseBranch      string
	scmProvider     string
	scmApiUrl       string
	scmToken        string
	commitAuthor    string
)

func NewRemediateCmd(remediator remediation.IRemediator, publisher pr.IPublisher) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remediate [path]",
		Short: "Fix vulnerable dependencies with Debricked's recommendations",
		Long: `Fix vulnerable dependencies in the repository in the given path with Debricked's recommendations.

The recommendations are fetched for the repository's current commit and matched to the manifests
that declare each package. Each matching manifest and its lock files are sent to Debricked's
remediation service, which decides what to change in them and returns the updated files. The CLI
validates them and writes them back. Nothing is written unless every file updates and validates.
The service can take a while: the CLI waits for it for up to --timeout seconds.

Only Node package managers (npm, yarn and pnpm) are supported for now. Other recommendations are
listed as skipped.

The files to update must have no uncommitted changes. Use --dry-run to see what would change
without writing anything. Without --create-pr, the updated files are left in the working tree for
you to review and commit.

With --create-pr, the updated files are committed to a fix branch, which is pushed to the "origin"
remote, and a pull request (a merge request on GitLab) is opened into the checked out branch, or
--base-branch. The working tree is left as it was. GitHub, GitLab, Azure DevOps, Bitbucket Cloud and
Bitbucket Data Center are supported. Branch names
follow the ones Debricked uses for the pull requests it opens:

  bulk (default): debricked-fix-bulk_fix-<first 16 characters of the scanned commit>
  per-cve:        debricked-fix-CVE_2021_23337-<first 16 characters of the scanned commit>

An open pull request from the same branch is updated. An open pull request for the same fix based
on an older commit is closed and replaced, whether the CLI or Debricked opened it.

The SCM token is read from --scm-token or DEBRICKED_SCM_TOKEN, then from the provider's usual
variable, and is never printed:

  github:           GITHUB_TOKEN or GH_TOKEN
  gitlab:           GITLAB_TOKEN, a token with the api scope (CI_JOB_TOKEN cannot open merge requests)
  azure-devops:     AZURE_DEVOPS_EXT_PAT or SYSTEM_ACCESSTOKEN, with Code (Read & write) access
  bitbucket:        BITBUCKET_TOKEN, a repository, project or workspace access token
  bitbucket-server: BITBUCKET_TOKEN, an HTTP access token with repository write permission

For azure-devops, --scm-api-url is the collection URL, e.g. https://dev.azure.com/org.

Exit codes:
Code | Meaning
---- | -------
0    | The files were updated, or would be with --dry-run
1    | The run failed
2    | No remediation is available for this repository
3    | The remediation service could not update the files
4    | The updated files did not pass validation
5    | The fix branch could not be pushed, or the pull request could not be opened`,
		PreRun: func(cmd *cobra.Command, _ []string) {
			_ = viper.BindPFlags(cmd.Flags())
		},
		RunE: RunE(remediator, publisher),
	}

	cmd.Flags().StringVarP(&repositoryName, RepositoryFlag, "r", "", "Repository name. Defaults to the name read from the git remote")
	cmd.Flags().StringVarP(&commitName, CommitFlag, "c", "", "Commit hash. Defaults to HEAD")
	cmd.Flags().StringArrayVar(&vulnerabilities, VulnerabilityFlag, []string{}, "Only fix this vulnerability ID or CVE. Can be repeated")
	cmd.Flags().StringArrayVar(&packages, PackageFlag, []string{}, "Only fix this package. Can be repeated")
	cmd.Flags().StringArrayVarP(&exclusions, ExclusionFlag, "e", exclusions, `Paths to exclude, in the same format as "debricked files find".`)
	cmd.Flags().StringArrayVar(&inclusions, InclusionFlag, []string{}, "Forces inclusion of specified terms, see the exclusion flag.")
	cmd.Flags().BoolVar(&dryRun, DryRunFlag, false, "Show what would change without writing any file")
	cmd.Flags().BoolVarP(&jsonPrint, JsonFlag, "j", false, "Print the result as JSON on stdout")
	cmd.Flags().StringVar(&sourceFile, SourceFileFlag, "", "Read recommendations from a local JSON file and update the files locally, instead of using the remediation service")
	_ = cmd.Flags().MarkHidden(SourceFileFlag)
	cmd.Flags().IntVar(&timeoutSeconds, TimeoutFlag, DefaultTimeoutSeconds, "Seconds to wait for the remediation service before giving up")

	cmd.Flags().BoolVar(&createPr, CreatePrFlag, false, "Commit the updated files to a fix branch, push it and open a pull request")
	cmd.Flags().StringVar(&prMode, PrModeFlag, pr.ModeBulk, "bulk opens one pull request for every fix, per-cve one pull request per vulnerability")
	cmd.Flags().StringVar(&baseBranch, BaseBranchFlag, "", "Branch the pull request targets, which must contain the checked out commit. Defaults to the checked out branch")
	cmd.Flags().StringVar(&scmProvider, ScmProviderFlag, provider.Auto, "SCM that hosts the repository: auto, github, gitlab, azure-devops, bitbucket or bitbucket-server")
	cmd.Flags().StringVar(&scmApiUrl, ScmApiUrlFlag, "", "SCM API URL, e.g. https://github.example.com/api/v3. Detected from the git remote for most hosts")
	cmd.Flags().StringVar(&scmToken, ScmTokenFlag, "", "SCM token used to push the branch and open the pull request. Defaults to DEBRICKED_SCM_TOKEN, then the provider's usual variable")
	cmd.Flags().StringVar(&commitAuthor, CommitAuthorFlag, "", `Commit author, "Name <email>". Defaults to "Debricked <noreply@debricked.com>"`)

	viper.MustBindEnv(RepositoryFlag)
	viper.MustBindEnv(CommitFlag)
	viper.MustBindEnv(ScmTokenFlag, "DEBRICKED_SCM_TOKEN")
	viper.MustBindEnv(BaseBranchFlag, "DEBRICKED_BASE_BRANCH")
	viper.MustBindEnv(ExclusionFlag)
	viper.MustBindEnv(InclusionFlag)

	return cmd
}

func RunE(remediator remediation.IRemediator, publisher pr.IPublisher) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		path := ""
		if len(args) > 0 {
			path = args[0]
		}

		ctx := cmd.Context()
		if seconds := viper.GetInt(TimeoutFlag); seconds > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
			defer cancel()
		}

		options := remediation.Options{
			RootPath:        path,
			Repository:      viper.GetString(RepositoryFlag),
			Commit:          viper.GetString(CommitFlag),
			Vulnerabilities: viper.GetStringSlice(VulnerabilityFlag),
			Packages:        viper.GetStringSlice(PackageFlag),
			Exclusions:      viper.GetStringSlice(ExclusionFlag),
			Inclusions:      viper.GetStringSlice(InclusionFlag),
			DryRun:          viper.GetBool(DryRunFlag),
			SourceFile:      viper.GetString(SourceFileFlag),
		}
		var result remediation.Result
		var err error
		if viper.GetBool(CreatePrFlag) {
			result, err = publisher.Publish(ctx, options, publishOptions())
		} else {
			result, err = remediator.Remediate(ctx, options)
		}
		if err != nil {
			cmd.SilenceUsage = true

			return cmderror.CommandError{Code: FailureExitCode, Err: err}
		}

		if err = printResult(cmd.OutOrStdout(), cmd.ErrOrStderr(), result, viper.GetBool(JsonFlag)); err != nil {
			return cmderror.CommandError{Code: FailureExitCode, Err: err}
		}

		return exitError(cmd, result)
	}
}

func publishOptions() pr.Options {
	return pr.Options{
		Mode:     viper.GetString(PrModeFlag),
		Base:     viper.GetString(BaseBranchFlag),
		CIBranch: ciBranch(os.Getenv),
		Author:   viper.GetString(CommitAuthorFlag),
		Provider: provider.Config{
			Provider:   viper.GetString(ScmProviderFlag),
			APIURL:     viper.GetString(ScmApiUrlFlag),
			Token:      viper.GetString(ScmTokenFlag),
			Repository: viper.GetString(RepositoryFlag),
			Getenv:     os.Getenv,
		},
	}
}

// ciBranch is the branch a CI pipeline runs for, as CI runners often check out a detached HEAD.
// Pull request builds check out a merge commit, which has no branch to target, so they give "".
func ciBranch(getenv func(string) string) string {
	if branch := getenv("CI_COMMIT_BRANCH"); branch != "" {
		return branch
	}
	// GITHUB_REF_NAME is "42/merge" on pull_request runs, whose GITHUB_REF is refs/pull/42/merge.
	if ref := getenv("GITHUB_REF"); strings.HasPrefix(ref, "refs/heads/") {
		return strings.TrimPrefix(ref, "refs/heads/")
	}
	if branch := getenv("BITBUCKET_BRANCH"); branch != "" && getenv("BITBUCKET_PR_ID") == "" {
		return branch
	}
	if ref := getenv("BUILD_SOURCEBRANCH"); strings.HasPrefix(ref, "refs/heads/") {
		return strings.TrimPrefix(ref, "refs/heads/")
	}

	return ""
}

func exitError(cmd *cobra.Command, result remediation.Result) error {
	var code int
	var message string
	switch {
	case result.Status == remediation.StatusNoRemediation:
		code, message = NoRemediationExitCode, "no remediation is available for this repository"
	// In per-cve mode, the pull requests already opened for other vulnerabilities count first.
	case result.HasFailedValidation() && !result.HasOpenedPullRequest():
		code, message = ValidationFailedExitCode, "the updated files did not pass validation, so nothing was written"
	case result.Status == remediation.StatusFailed && len(result.PullRequests) == 0:
		code, message = ApplyFailedExitCode, "the files could not be updated, so nothing was written"
	case result.HasFailedPullRequest():
		code, message = PullRequestFailedExitCode, "at least one pull request could not be opened"
	default:
		return nil
	}
	cmd.SilenceUsage = true

	return cmderror.CommandError{Code: code, Err: errors.New(message)}
}

func printResult(out io.Writer, errOut io.Writer, result remediation.Result, asJson bool) error {
	if asJson {
		encoded, err := json.Marshal(result)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, string(encoded))

		return err
	}

	for _, target := range result.Targets {
		recommendation := target.Recommendation
		_, _ = fmt.Fprintf(
			out,
			"%s %s -> %s (%s)\n",
			recommendation.Package,
			recommendation.CurrentVersion,
			recommendation.FixedVersion,
			vulnerabilityLabel(recommendation.VulnerabilityID, recommendation.CVE),
		)
		for _, manifest := range target.Manifests {
			_, _ = fmt.Fprintf(out, " * %s\n", manifest)
		}
	}
	if len(result.Changes) > 0 {
		_, _ = fmt.Fprintln(out, "Changed files:")
		for _, change := range result.Changes {
			_, _ = fmt.Fprintf(out, "  %s\n", change.Path)
		}
	}

	if len(result.Skipped) > 0 {
		_, _ = fmt.Fprintln(errOut, "Skipped:")
		for _, skip := range result.Skipped {
			_, _ = fmt.Fprintf(errOut, "  %s %s: %s\n", skip.Recommendation.Package, skip.Recommendation.FixedVersion, skip.Reason)
		}
	}
	if len(result.Failed) > 0 {
		_, _ = fmt.Fprintln(errOut, "Failed:")
		for _, failure := range result.Failed {
			location := failure.Manifest
			if failure.Path != "" && failure.Path != failure.Manifest {
				location = fmt.Sprintf("%s (%s)", failure.Manifest, failure.Path)
			}
			_, _ = fmt.Fprintf(errOut, "  %s, %s: %s\n", location, failure.Stage, failure.Reason)
		}
	}
	_, _ = fmt.Fprintf(
		errOut,
		"Fixes: %d, files changed: %d, skipped: %d, failed: %d\n",
		len(result.Targets),
		len(result.Changes),
		len(result.Skipped),
		len(result.Failed),
	)
	printPullRequests(out, errOut, result.PullRequests)
	switch {
	case result.Status == remediation.StatusDryRun:
		_, _ = fmt.Fprintln(errOut, "Dry run: no files were written")
	case result.WorkingTreeError != "":
		_, _ = fmt.Fprintf(errOut, "The working tree could not be restored: %s. Check the checked out branch and discard the changed files\n", result.WorkingTreeError)
	case result.HasFailedPullRequest():
		_, _ = fmt.Fprintln(errOut, "Not every pull request could be opened. The working tree is unchanged")
	case result.Status == remediation.StatusApplied && len(result.PullRequests) > 0:
		_, _ = fmt.Fprintln(errOut, "The fixes were committed to the fix branch. The working tree is unchanged")
	case result.Status == remediation.StatusApplied:
		_, _ = fmt.Fprintln(errOut, "Files written. Review and commit them")
	}

	return nil
}

func printPullRequests(out io.Writer, errOut io.Writer, pullRequests []remediation.PullRequest) {
	if len(pullRequests) == 0 {
		return
	}
	_, _ = fmt.Fprintln(out, "Pull requests:")
	for _, pullRequest := range pullRequests {
		switch pullRequest.Action {
		case remediation.PullRequestPlanned:
			_, _ = fmt.Fprintf(out, "  would open %s -> %s: %s\n", pullRequest.Branch, pullRequest.Base, pullRequest.Title)
		case remediation.PullRequestFailed:
			_, _ = fmt.Fprintf(out, "  failed %s -> %s\n", pullRequest.Branch, pullRequest.Base)
			_, _ = fmt.Fprintf(errOut, "Pull request %s failed: %s\n", pullRequest.Branch, pullRequest.Error)
		default:
			_, _ = fmt.Fprintf(out, "  %s %s (%s -> %s)\n", pullRequest.Action, pullRequest.URL, pullRequest.Branch, pullRequest.Base)
		}
		for _, closed := range pullRequest.Closed {
			_, _ = fmt.Fprintf(out, "    replaced %s\n", closed)
		}
	}
}

func vulnerabilityLabel(id, cve string) string {
	if cve != "" {
		return cve
	}

	return id
}
