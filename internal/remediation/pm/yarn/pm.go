package yarn

import (
	"bytes"

	"github.com/debricked/cli/internal/remediation/pm/util"
)

const Name = "yarn"

type Pm struct {
	name string
}

func NewPm() Pm {
	return Pm{
		name: Name,
	}
}

func (pm Pm) Name() string {
	return pm.name
}

func (Pm) LockFiles() map[string]util.FileValidator {
	return map[string]util.FileValidator{
		"yarn.lock": validateYarnLock,
	}
}

func (Pm) Manifests() map[string]util.FileValidator {
	return map[string]util.FileValidator{}
}

// validateYarnLock parses the YAML lock files of yarn 2 and later, which start with a __metadata
// entry. The yarn 1 format is not YAML, so for it only the content is checked to be non-empty.
func validateYarnLock(content []byte) error {
	if bytes.Contains(content, []byte("__metadata:")) {
		return util.ValidateYAMLMapping(content)
	}
	if len(bytes.TrimSpace(content)) == 0 {
		return util.ErrInvalidFormat
	}

	return nil
}
