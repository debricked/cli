// Package updater gets updated dependency files from the remediation service.
//
// The service decides what changes in the manifest and in the lock files. The CLI uploads each
// file, gets an ID for it, then asks for the files to be updated with the packages to fix and
// writes back what the service returns. Only Node package managers (npm, yarn and pnpm) are
// supported by the service for now.
package updater

import (
	"context"
	"errors"
)

var ErrUpdateFailed = errors.New("the remediation service could not update the files")

// File is a dependency file to upload.
type File struct {
	// Path is relative to the repository root, with forward slashes.
	Path       string
	Content    []byte
	Repository string
	Commit     string
}

// Package is a package to update and the version to update it to.
type Package struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// UpdateRequest asks for the uploaded files to be updated with the packages.
type UpdateRequest struct {
	FileIDs  []string  `json:"fileIds"`
	Packages []Package `json:"packages"`
}

// UpdatedFile is the new content of an uploaded file. Files the service leaves out are unchanged.
type UpdatedFile struct {
	FileID  string `json:"fileId"`
	Content string `json:"content"`
}

type IFileUpdater interface {
	// Upload sends one file and returns the ID the service gave it.
	Upload(ctx context.Context, file File) (string, error)
	// Update returns the new content of the uploaded files that changed.
	Update(ctx context.Context, request UpdateRequest) ([]UpdatedFile, error)
}
