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
	RequestIDFlag  = "request-id"
	CveFlag        = "cve"
	JsonFlag       = "json"

	FailureExitCode = 1
)

var (
	repository string
	requestID  string
	cves       []string
	jsonPrint  bool
)

func NewRemediateCmd(remediator remediation.IRemediator) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remediate [path]",
		Short: "Apply the fixes of a Debricked fix scan to the local files",
		Long: `Apply the fixes Debricked computed for a fix scan to the repository in the given path.

The fixes of the fix scan identified by --request-id are fetched from Debricked, which records a
pull request for them, and the updated files are written to the working tree of the checked out
branch. Nothing is committed: review the changes, then commit and push them and open the pull
request, or discard them with git checkout.

The files to update must have no uncommitted changes, so that none are lost.`,
		Args: cobra.MaximumNArgs(1),
		PreRun: func(cmd *cobra.Command, _ []string) {
			_ = viper.BindPFlags(cmd.Flags())
		},
		RunE: RunE(remediator),
	}

	cmd.Flags().StringVarP(&repository, RepositoryFlag, "r", "", "Repository name. Defaults to the name read from the git remote")
	cmd.Flags().StringVar(&requestID, RequestIDFlag, "", "ID of the fix scan whose fixes to apply")
	cmd.Flags().StringSliceVar(&cves, CveFlag, []string{}, "Only apply the fixes for these CVEs. Can be repeated or comma-separated")
	cmd.Flags().BoolVarP(&jsonPrint, JsonFlag, "j", false, "Print the result as JSON")
	_ = cmd.MarkFlagRequired(RequestIDFlag)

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
			RequestID:  viper.GetString(RequestIDFlag),
			CVEs:       viper.GetStringSlice(CveFlag),
		})
		if err != nil {
			cmd.SilenceUsage = true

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

	for _, fix := range result.Fixes {
		_, _ = fmt.Fprintf(out, "%s %s -> %s (%s)\n", fix.Package, fix.CurrentVersion, fix.FixedVersion, fix.CVE)
	}
	if len(result.UpdatedFiles) == 0 {
		_, _ = fmt.Fprintln(out, "No files to update")
	} else {
		_, _ = fmt.Fprintln(out, "Updated files:")
		for _, path := range result.UpdatedFiles {
			_, _ = fmt.Fprintf(out, "  %s\n", path)
		}
	}
	_, _ = fmt.Fprintf(out, "PR #%d created in backend\n", result.PullRequestID)
	if len(result.UpdatedFiles) > 0 {
		_, _ = fmt.Fprintln(out, "Review the changes, then commit and push them, or discard them with git checkout")
	}

	return nil
}
