package updater

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"sync"
)

// LocalUpdater stands in for the remediation service, for tests, demos and running offline.
// It mimics the service for npm only:
//   - package.json: the version in a dependency range is replaced, keeping its operator,
//     so "^4.17.20" becomes "^4.17.21".
//   - package-lock.json and npm-shrinkwrap.json: the same, plus the installed "version" of the
//     package. "resolved" and "integrity" are left as they were, so the lock file is not
//     installable as is; the real service regenerates it.
//   - Other lock files, such as yarn.lock and pnpm-lock.yaml, are left unchanged.
type LocalUpdater struct {
	mutex  sync.Mutex
	files  map[string]File
	nextID int
}

func NewLocalUpdater() *LocalUpdater {
	return &LocalUpdater{files: map[string]File{}}
}

func (u *LocalUpdater) Upload(ctx context.Context, file File) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	u.mutex.Lock()
	defer u.mutex.Unlock()

	u.nextID++
	id := "local-" + strconv.Itoa(u.nextID)
	u.files[id] = file

	return id, nil
}

func (u *LocalUpdater) Update(ctx context.Context, request UpdateRequest) ([]UpdatedFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	u.mutex.Lock()
	defer u.mutex.Unlock()

	updated := []UpdatedFile{}
	for _, id := range request.FileIDs {
		file, ok := u.files[id]
		if !ok {
			return nil, fmt.Errorf("%w. Unknown file ID %s", ErrUpdateFailed, id)
		}

		content := string(file.Content)
		switch path.Base(file.Path) {
		case "package.json":
			content = updateRanges(content, request.Packages)
		case "package-lock.json", "npm-shrinkwrap.json":
			content = updateInstalledVersions(updateRanges(content, request.Packages), request.Packages)
		}

		if content != string(file.Content) {
			updated = append(updated, UpdatedFile{FileID: id, Content: content})
		}
	}

	return updated, nil
}

// rangeOperator matches the operator before the version in a dependency range, e.g. "^" or ">=".
const rangeOperator = `[~^>=<v ]*`

// updateRanges replaces the version in `"name": "^1.2.3"` entries.
func updateRanges(content string, packages []Package) string {
	for _, pkg := range packages {
		pattern := regexp.MustCompile(`("` + regexp.QuoteMeta(pkg.Name) + `"\s*:\s*"` + rangeOperator + `)[0-9][^"]*(")`)
		content = pattern.ReplaceAllString(content, "${1}"+pkg.Version+"${2}")
	}

	return content
}

// updateInstalledVersions replaces the "version" of the package in lock file entries, both
// `"node_modules/name": {` (lockfileVersion 2 and 3) and `"name": {` (lockfileVersion 1).
func updateInstalledVersions(content string, packages []Package) string {
	for _, pkg := range packages {
		pattern := regexp.MustCompile(
			`("(?:[^"]*node_modules/)?` + regexp.QuoteMeta(pkg.Name) + `"\s*:\s*\{[^{}]*?"version"\s*:\s*")[^"]*(")`,
		)
		content = pattern.ReplaceAllString(content, "${1}"+pkg.Version+"${2}")
	}

	return content
}
