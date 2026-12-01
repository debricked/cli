package remediate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/debricked/cli/internal/cmd/cmderror"
	"github.com/debricked/cli/internal/file"
	"github.com/debricked/cli/internal/remediation"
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

	DefaultTimeoutSeconds = 600

	FailureExitCode          = 1
	NoRemediationExitCode    = 2
	ApplyFailedExitCode      = 3
	ValidationFailedExitCode = 4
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
)

func NewRemediateCmd(remediator remediation.IRemediator) *cobra.Command {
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
without writing anything. Creating a branch and a pull request is not available yet: review and
commit the updated files yourself.

Exit codes:
Code | Meaning
---- | -------
0    | The files were updated, or would be with --dry-run
1    | The run failed
2    | No remediation is available for this repository
3    | The remediation service could not update the files
4    | The updated files did not pass validation`,
		PreRun: func(cmd *cobra.Command, _ []string) {
			_ = viper.BindPFlags(cmd.Flags())
		},
		RunE: RunE(remediator),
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

	viper.MustBindEnv(RepositoryFlag)
	viper.MustBindEnv(CommitFlag)
	viper.MustBindEnv(ExclusionFlag)
	viper.MustBindEnv(InclusionFlag)

	return cmd
}

func RunE(remediator remediation.IRemediator) func(*cobra.Command, []string) error {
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

		result, err := remediator.Remediate(ctx, remediation.Options{
			RootPath:        path,
			Repository:      viper.GetString(RepositoryFlag),
			Commit:          viper.GetString(CommitFlag),
			Vulnerabilities: viper.GetStringSlice(VulnerabilityFlag),
			Packages:        viper.GetStringSlice(PackageFlag),
			Exclusions:      viper.GetStringSlice(ExclusionFlag),
			Inclusions:      viper.GetStringSlice(InclusionFlag),
			DryRun:          viper.GetBool(DryRunFlag),
			SourceFile:      viper.GetString(SourceFileFlag),
		})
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

func exitError(cmd *cobra.Command, result remediation.Result) error {
	var code int
	var message string
	switch {
	case result.Status == remediation.StatusNoRemediation:
		code, message = NoRemediationExitCode, "no remediation is available for this repository"
	case result.HasFailedValidation():
		code, message = ValidationFailedExitCode, "the updated files did not pass validation, so nothing was written"
	case result.Status == remediation.StatusFailed:
		code, message = ApplyFailedExitCode, "the files could not be updated, so nothing was written"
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
	switch result.Status {
	case remediation.StatusDryRun:
		_, _ = fmt.Fprintln(errOut, "Dry run: no files were written")
	case remediation.StatusApplied:
		_, _ = fmt.Fprintln(errOut, "Files written. Review and commit them")
	}

	return nil
}

func vulnerabilityLabel(id, cve string) string {
	if cve != "" {
		return cve
	}

	return id
}
