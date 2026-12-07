// Package pm lists the package managers whose files the remediation service can update. Each one
// maps file names to the function that validates an updated file of that type.
package pm

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"

	"github.com/debricked/cli/internal/remediation/pm/npm"
	"github.com/debricked/cli/internal/remediation/pm/pnpm"
	"github.com/debricked/cli/internal/remediation/pm/util"
	"github.com/debricked/cli/internal/remediation/pm/yarn"
)

var (
	ErrEmptyFile       = errors.New("the updated file is empty")
	ErrUnsupportedFile = errors.New("no package manager supports this file type")
)

type IPm interface {
	Name() string
	LockFiles() map[string]util.FileValidator
	Manifests() map[string]util.FileValidator
}

// Pms are the package managers the remediation service supports: Node only for now.
func Pms() []IPm {
	return []IPm{
		npm.NewPm(),
		yarn.NewPm(),
		pnpm.NewPm(),
	}
}

// ecosystemPms maps the ecosystem of a recommendation to the package manager that lists its
// manifests. yarn and pnpm projects use npm's package.json.
var ecosystemPms = map[string]string{
	npm.Name:  npm.Name,
	yarn.Name: npm.Name,
	pnpm.Name: npm.Name,
}

var validators = validatorsByFileName(Pms())

func validatorsByFileName(pms []IPm) map[string]util.FileValidator {
	all := map[string]util.FileValidator{}
	for _, packageManager := range pms {
		maps.Copy(all, packageManager.LockFiles())
		maps.Copy(all, packageManager.Manifests())
	}

	return all
}

// validatorFor finds the validator for a file by its name. A name can also be a pattern, such as
// "*.csproj", for file types whose names vary.
func validatorFor(validators map[string]util.FileValidator, path string) util.FileValidator {
	name := filepath.Base(path)
	if validator, found := validators[name]; found {
		return validator
	}
	for pattern, validator := range validators {
		if matched, _ := filepath.Match(pattern, name); matched {
			return validator
		}
	}

	return nil
}

// Validate checks that an updated file can still be parsed. A file type that no package manager
// lists is rejected, so nothing unchecked is written.
func Validate(path string, content []byte) error {
	if len(bytes.TrimSpace(content)) == 0 {
		return ErrEmptyFile
	}
	validator := validatorFor(validators, path)
	if validator == nil {
		return fmt.Errorf("%w: %s", ErrUnsupportedFile, filepath.Base(path))
	}
	if err := validator(content); err != nil {
		return fmt.Errorf("the updated file is not valid. %w", err)
	}

	return nil
}

// IsSupportedEcosystem is true if the remediation service can update packages of the ecosystem.
func IsSupportedEcosystem(ecosystem string) bool {
	return pmFor(ecosystem) != nil
}

// IsManifestOf is true if the file is a manifest that declares packages of the ecosystem.
func IsManifestOf(ecosystem string, path string) bool {
	packageManager := pmFor(ecosystem)
	if packageManager == nil {
		return false
	}

	return validatorFor(packageManager.Manifests(), path) != nil
}

// IsLockFile is true if any package manager lists the file as a lock file.
func IsLockFile(path string) bool {
	return validatorFor(lockFileValidators, path) != nil
}

// IsLockFileOf is true if lockFile is the lock file of a package manager that uses manifest.
func IsLockFileOf(manifest string, lockFile string) bool {
	for _, packageManager := range Pms() {
		if validatorFor(packageManager.LockFiles(), lockFile) != nil && IsManifestOf(packageManager.Name(), manifest) {
			return true
		}
	}

	return false
}

var lockFileValidators = lockFileValidatorsOf(Pms())

func lockFileValidatorsOf(pms []IPm) map[string]util.FileValidator {
	all := map[string]util.FileValidator{}
	for _, packageManager := range pms {
		maps.Copy(all, packageManager.LockFiles())
	}

	return all
}

func pmFor(ecosystem string) IPm {
	name, ok := ecosystemPms[strings.ToLower(ecosystem)]
	if !ok {
		return nil
	}
	for _, packageManager := range Pms() {
		if packageManager.Name() == name {
			return packageManager
		}
	}

	return nil
}
