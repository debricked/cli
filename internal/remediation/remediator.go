// Package remediation applies Debricked's vulnerability fix recommendations to a repository, from
// the customer's own environment.
//
// The remediation service decides what changes: the CLI uploads each manifest and its lock files,
// asks for them to be updated with the packages to fix, and writes back what the service returns.
package remediation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/debricked/cli/internal/file"
	"github.com/debricked/cli/internal/git"
	"github.com/debricked/cli/internal/remediation/pm"
	"github.com/debricked/cli/internal/remediation/source"
	"github.com/debricked/cli/internal/remediation/updater"
	goGit "github.com/go-git/go-git/v5"
	"golang.org/x/mod/semver"
)

var (
	ErrNotRepository = errors.New("not a git repository")
	ErrUncommitted   = errors.New("files to update have uncommitted changes")
	ErrWrite         = errors.New("failed to write the updated files")
)

type Options struct {
	// RootPath is the repository root. Empty means the working directory.
	RootPath string
	// Repository and Commit default to the values read from the git repository.
	Repository      string
	Commit          string
	Vulnerabilities []string
	Packages        []string
	Exclusions      []string
	Inclusions      []string
	// DryRun computes the updated files without writing them.
	DryRun bool
	// SourceFile, if set, reads recommendations from a local JSON file and updates the files
	// locally, instead of using the remediation service.
	SourceFile string
}

type IRemediator interface {
	Remediate(ctx context.Context, options Options) (Result, error)
}

type Remediator struct {
	finder  file.IFinder
	source  source.IRecommendationSource
	updater updater.IFileUpdater
}

func NewRemediator(finder file.IFinder, recommendationSource source.IRecommendationSource, fileUpdater updater.IFileUpdater) *Remediator {
	return &Remediator{finder: finder, source: recommendationSource, updater: fileUpdater}
}

// manifestGroup is a manifest and its lock files, relative to the repository root.
type manifestGroup struct {
	manifest  string
	lockFiles []string
}

func (r *Remediator) Remediate(ctx context.Context, options Options) (Result, error) {
	rootPath := options.RootPath
	if rootPath == "" {
		rootPath = "."
	}

	repo, repository, commit, err := identify(rootPath, options.Repository, options.Commit)
	if err != nil {
		return Result{}, err
	}

	recommendationSource, fileUpdater := r.source, r.updater
	if options.SourceFile != "" {
		recommendationSource = source.FileSource{Path: options.SourceFile}
		fileUpdater = updater.NewLocalUpdater()
	}

	recommendations, err := recommendationSource.GetRecommendations(ctx, source.Request{
		Repository:      repository,
		Commit:          commit,
		Vulnerabilities: options.Vulnerabilities,
		Packages:        options.Packages,
	})
	if err != nil {
		return Result{}, err
	}

	groups, err := r.finder.GetGroups(file.DebrickedOptions{
		RootPath:   rootPath,
		Exclusions: options.Exclusions,
		Inclusions: options.Inclusions,
	})
	if err != nil {
		return Result{}, err
	}
	manifests := manifestGroups(rootPath, groups.ToSlice())

	result := Result{
		Repository: repository,
		Commit:     commit,
		Targets:    []Target{},
		Skipped:    []Skip{},
		Changes:    []FileChange{},
		Failed:     []Failure{},
	}
	for _, recommendation := range recommendations {
		target, skip := plan(recommendation, manifests)
		if skip != nil {
			result.Skipped = append(result.Skipped, *skip)

			continue
		}
		result.Targets = append(result.Targets, *target)
	}

	if len(result.Targets) == 0 {
		result.Status = StatusNoRemediation

		return result, nil
	}

	packagesByManifest := packagesByManifest(result.Targets)
	if !options.DryRun {
		if err = checkCommitted(repo, rootPath, filesOf(manifests, packagesByManifest)); err != nil {
			return result, err
		}
	}

	for _, group := range manifests {
		packages, ok := packagesByManifest[group.manifest]
		if !ok {
			continue
		}
		changes, failure := r.update(ctx, fileUpdater, rootPath, repository, commit, group, packages)
		if failure != nil {
			result.Failed = append(result.Failed, *failure)

			continue
		}
		result.Changes = append(result.Changes, changes...)
	}

	switch {
	case len(result.Failed) > 0:
		result.Status = StatusFailed
	case len(result.Changes) == 0:
		result.Status = StatusNoRemediation
	case options.DryRun:
		result.Status = StatusDryRun
	default:
		if err = write(rootPath, result.Changes); err != nil {
			return result, err
		}
		result.Status = StatusApplied
	}

	return result, nil
}

// update uploads the files of one manifest, asks for them to be updated with the packages and
// validates what comes back.
func (r *Remediator) update(
	ctx context.Context,
	fileUpdater updater.IFileUpdater,
	rootPath, repository, commit string,
	group manifestGroup,
	packages []updater.Package,
) ([]FileChange, *Failure) {
	fail := func(stage Stage, filePath string, err error) *Failure {
		return &Failure{Manifest: group.manifest, Path: filePath, Stage: stage, Reason: err.Error()}
	}

	pathsByID := map[string]string{}
	fileIDs := []string{}
	for _, filePath := range append([]string{group.manifest}, group.lockFiles...) {
		content, err := os.ReadFile(filepath.Join(rootPath, filepath.FromSlash(filePath)))
		if err != nil {
			return nil, fail(StageUpdate, filePath, err)
		}
		id, err := fileUpdater.Upload(ctx, updater.File{Path: filePath, Content: content, Repository: repository, Commit: commit})
		if err != nil {
			return nil, fail(StageUpdate, filePath, err)
		}
		pathsByID[id] = filePath
		fileIDs = append(fileIDs, id)
	}

	updatedFiles, err := fileUpdater.Update(ctx, updater.UpdateRequest{FileIDs: fileIDs, Packages: packages})
	if err != nil {
		return nil, fail(StageUpdate, "", err)
	}

	changes := []FileChange{}
	for _, updated := range updatedFiles {
		filePath, ok := pathsByID[updated.FileID]
		if !ok {
			return nil, fail(StageUpdate, "", fmt.Errorf("%w. The response has an unknown file ID %s", updater.ErrUpdateFailed, updated.FileID))
		}
		if err = pm.Validate(filePath, []byte(updated.Content)); err != nil {
			return nil, fail(StageValidate, filePath, err)
		}
		changes = append(changes, FileChange{Path: filePath, Manifest: group.manifest, Content: updated.Content})
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })

	return changes, nil
}

// identify opens the repository and returns its name and commit, read from git unless given.
func identify(rootPath, repository, commit string) (*goGit.Repository, string, string, error) {
	repo, err := git.FindRepository(rootPath)
	if err != nil {
		return nil, "", "", fmt.Errorf("%w at %s. Run the command from the repository root. %s", ErrNotRepository, rootPath, err)
	}

	if repository == "" {
		repository, err = git.FindRepositoryName(repo, rootPath)
		if err != nil {
			return nil, "", "", fmt.Errorf("failed to find the repository name. Set it with --repository. %s", err)
		}
	}
	if commit == "" {
		commit, err = git.FindCommitHash(repo)
		if err != nil {
			return nil, "", "", fmt.Errorf("failed to find the commit. Set it with --commit. %s", err)
		}
	}

	return repo, repository, commit, nil
}

func manifestGroups(rootPath string, groups []file.Group) []manifestGroup {
	manifests := []manifestGroup{}
	for _, group := range groups {
		if !group.HasFile() {
			continue
		}
		lockFiles := []string{}
		for _, lockFile := range group.LockFiles {
			lockFiles = append(lockFiles, relative(rootPath, lockFile))
		}
		manifests = append(manifests, manifestGroup{manifest: relative(rootPath, group.ManifestFile), lockFiles: lockFiles})
	}
	manifests = attachStrayLockFiles(manifests)
	for i := range manifests {
		sort.Strings(manifests[i].lockFiles)
		// A stray lock file can also be listed in its manifest's group already.
		manifests[i].lockFiles = slices.Compact(manifests[i].lockFiles)
	}
	sort.Slice(manifests, func(i, j int) bool { return manifests[i].manifest < manifests[j].manifest })

	return manifests
}

// attachStrayLockFiles moves a lock file that the finder reports as a manifest of its own, such as
// npm-shrinkwrap.json, into the group of its package manager's manifest in the same directory.
// Otherwise the manifest would be updated without its lock file, and the two would no longer match.
func attachStrayLockFiles(manifests []manifestGroup) []manifestGroup {
	byDirectory := map[string][]int{}
	for i, group := range manifests {
		if !pm.IsLockFile(group.manifest) {
			directory := path.Dir(group.manifest)
			byDirectory[directory] = append(byDirectory[directory], i)
		}
	}

	attached := map[int]bool{}
	for i, group := range manifests {
		if !pm.IsLockFile(group.manifest) {
			continue
		}
		for _, owner := range byDirectory[path.Dir(group.manifest)] {
			if pm.IsLockFileOf(manifests[owner].manifest, group.manifest) {
				manifests[owner].lockFiles = append(manifests[owner].lockFiles, group.manifest)
				manifests[owner].lockFiles = append(manifests[owner].lockFiles, group.lockFiles...)
				attached[i] = true

				break
			}
		}
	}

	kept := []manifestGroup{}
	for i, group := range manifests {
		if !attached[i] {
			kept = append(kept, group)
		}
	}

	return kept
}

func relative(rootPath, filePath string) string {
	if rel, err := filepath.Rel(rootPath, filePath); err == nil {
		filePath = rel
	}

	return filepath.ToSlash(filePath)
}

// plan picks the manifests a recommendation applies to, or says why it can't be applied.
func plan(recommendation source.Recommendation, manifests []manifestGroup) (*Target, *Skip) {
	if recommendation.FixedVersion == "" {
		return nil, &Skip{Recommendation: recommendation, Reason: "no fixed version available"}
	}
	if !pm.IsSupportedEcosystem(recommendation.Ecosystem) {
		return nil, &Skip{
			Recommendation: recommendation,
			Reason:         fmt.Sprintf("ecosystem %q is not supported by the remediation service yet", recommendation.Ecosystem),
		}
	}

	hints := map[string]bool{}
	for _, hint := range recommendation.ManifestHints {
		hints[filepath.ToSlash(filepath.Clean(hint))] = true
	}

	matched := []string{}
	for _, group := range manifests {
		if !pm.IsManifestOf(recommendation.Ecosystem, group.manifest) {
			continue
		}
		if len(hints) > 0 && !hints[group.manifest] {
			continue
		}
		matched = append(matched, group.manifest)
	}

	if len(matched) == 0 {
		return nil, &Skip{Recommendation: recommendation, Reason: "no matching manifest found in the repository"}
	}

	return &Target{Recommendation: recommendation, Manifests: matched}, nil
}

// packagesByManifest lists the packages to update in each manifest. When several
// recommendations fix the same package, the highest fixed version wins, since it fixes them all.
func packagesByManifest(targets []Target) map[string][]updater.Package {
	versions := map[string]map[string]string{}
	for _, target := range targets {
		name, version := target.Recommendation.Package, target.Recommendation.FixedVersion
		for _, manifest := range target.Manifests {
			if versions[manifest] == nil {
				versions[manifest] = map[string]string{}
			}
			if current, ok := versions[manifest][name]; !ok || compareVersions(version, current) > 0 {
				versions[manifest][name] = version
			}
		}
	}

	packages := map[string][]updater.Package{}
	for manifest, byName := range versions {
		for name, version := range byName {
			packages[manifest] = append(packages[manifest], updater.Package{Name: name, Version: version})
		}
		sort.Slice(packages[manifest], func(i, j int) bool { return packages[manifest][i].Name < packages[manifest][j].Name })
	}

	return packages
}

func compareVersions(a, b string) int {
	va, vb := "v"+strings.TrimPrefix(a, "v"), "v"+strings.TrimPrefix(b, "v")
	if semver.IsValid(va) && semver.IsValid(vb) {
		return semver.Compare(va, vb)
	}

	return strings.Compare(a, b)
}

func filesOf(manifests []manifestGroup, packages map[string][]updater.Package) []string {
	files := []string{}
	for _, group := range manifests {
		if _, ok := packages[group.manifest]; ok {
			files = append(files, group.manifest)
			files = append(files, group.lockFiles...)
		}
	}

	return files
}

// checkCommitted makes sure the files match HEAD, so writing them can't lose local changes.
func checkCommitted(repo *goGit.Repository, rootPath string, files []string) error {
	commit, err := git.FindCommit(repo)
	if err != nil {
		return fmt.Errorf("failed to read HEAD. %s", err)
	}
	tree, err := commit.Tree()
	if err != nil {
		return fmt.Errorf("failed to read HEAD. %s", err)
	}

	uncommitted := []string{}
	for _, filePath := range files {
		committed, err := tree.File(filePath)
		if err != nil {
			uncommitted = append(uncommitted, filePath)

			continue
		}
		committedContent, err := committed.Contents()
		if err != nil {
			return fmt.Errorf("failed to read %s at HEAD. %s", filePath, err)
		}
		content, err := os.ReadFile(filepath.Join(rootPath, filepath.FromSlash(filePath)))
		if err != nil || string(content) != committedContent {
			uncommitted = append(uncommitted, filePath)
		}
	}

	if len(uncommitted) > 0 {
		return fmt.Errorf("%w: %s. Commit or stash them first", ErrUncommitted, strings.Join(uncommitted, ", "))
	}

	return nil
}

func write(rootPath string, changes []FileChange) error {
	for i, change := range changes {
		filePath := filepath.Join(rootPath, filepath.FromSlash(change.Path))
		mode := os.FileMode(0644)
		if info, err := os.Stat(filePath); err == nil {
			mode = info.Mode().Perm()
		}
		if err := os.WriteFile(filePath, []byte(change.Content), mode); err != nil {
			written := []string{}
			for _, done := range changes[:i] {
				written = append(written, done.Path)
			}

			return fmt.Errorf("%w. %s. Already written: [%s]. Restore them with git checkout", ErrWrite, err, strings.Join(written, ", "))
		}
	}

	return nil
}
