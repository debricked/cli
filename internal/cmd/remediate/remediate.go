package remediate

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/debricked/cli/internal/cmd/cmderror"
	"github.com/debricked/cli/internal/remediation"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

const (
	RepositoryFlag = "repository"
	CveFlag        = "cve"
	AllFlag        = "all"
	BranchFlag     = "branch"
	JsonFlag       = "json"

	FailureExitCode = 1
)

var (
	repository string
	cves       []string
	all        bool
	branch     string
	jsonPrint  bool
)

func NewRemediateCmd(remediator remediation.IRemediator) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remediate [path]",
		Short: "Fix vulnerable dependencies in the local files",
		Long: `Fix vulnerable dependencies in the repository in the given path.

Debricked computes the dependency updates that fix the given CVEs, or every known vulnerability
with --all, records a pull request for them and returns the updated files. They are written to
the working tree of the checked out branch. Nothing is committed: review the changes, then commit
them (a commit message is suggested) and push them, or discard them with git checkout.

The working tree must be clean, as "git status" reports it: no staged, unstaged or untracked
files. The command stops before contacting Debricked otherwise, so that the fixes are the only
changes to review. git must be installed.`,
		Args: cobra.MaximumNArgs(1),
		PreRun: func(cmd *cobra.Command, _ []string) {
			_ = viper.BindPFlags(cmd.Flags())
		},
		RunE: RunE(remediator),
	}

	cmd.Flags().StringVarP(&repository, RepositoryFlag, "r", "", `Repository, "owner/name". Defaults to the name read from the git remote`)
	cmd.Flags().StringSliceVar(&cves, CveFlag, []string{}, "CVE to fix. Can be repeated or comma-separated")
	cmd.Flags().BoolVar(&all, AllFlag, false, "Fix every known vulnerability instead of the given CVEs")
	cmd.Flags().StringVarP(&branch, BranchFlag, "b", "", "Branch to compute the fixes from. Defaults to the checked out branch")
	cmd.Flags().BoolVarP(&jsonPrint, JsonFlag, "j", false, "Print the result as JSON")
	cmd.MarkFlagsMutuallyExclusive(CveFlag, AllFlag)

	return cmd
}

func RunE(remediator remediation.IRemediator) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		path := ""
		if len(args) > 0 {
			path = args[0]
		}
		result, err := remediator.Remediate(remediation.Options{
			RootPath:   path,
			Repository: viper.GetString(RepositoryFlag),
			CVEs:       viper.GetStringSlice(CveFlag),
			All:        viper.GetBool(AllFlag),
			Branch:     viper.GetString(BranchFlag),
		})
		if err != nil {
			cmd.SilenceUsage = true
			if result.PullRequestID > 0 {
				// The backend recorded the pull request before the failure: say so, as running the
				// command again records another one.
				err = fmt.Errorf("%w. PR #%d was already created in the backend", err, result.PullRequestID)
			}

			return cmderror.CommandError{Code: FailureExitCode, Err: err}
		}

		return printResult(cmd.OutOrStdout(), result, viper.GetBool(JsonFlag))
	}
}

func printResult(out io.Writer, result remediation.Result, asJson bool) error {
	if asJson {
		encoded, err := json.Marshal(result)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, string(encoded))

		return err
	}

	if len(result.UpdatedFiles) == 0 {
		_, _ = fmt.Fprintln(out, "No files to update")
	} else {
		if result.RecommendedVersion != "" {
			_, _ = fmt.Fprintf(out, "Recommended version: %s\n", result.RecommendedVersion)
		}
		_, _ = fmt.Fprintln(out, "Updated files:")
		for _, path := range result.UpdatedFiles {
			_, _ = fmt.Fprintf(out, "  %s\n", path)
		}
	}
	if result.PullRequestID > 0 {
		_, _ = fmt.Fprintf(out, "PR #%d created in backend\n", result.PullRequestID)
	}
	if len(result.UpdatedFiles) > 0 {
		_, _ = fmt.Fprintln(out, "Review the changes, then commit and push them, or discard them with git checkout")
		if result.CommitMessage != "" {
			_, _ = fmt.Fprintf(out, "Suggested commit message:\n\n%s\n", result.CommitMessage)
		}
	}

	return nil
}
