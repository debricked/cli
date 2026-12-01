package pnpm

import "github.com/debricked/cli/internal/remediation/pm/util"

const Name = "pnpm"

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
		"pnpm-lock.yaml": util.ValidateYAMLMapping,
	}
}

func (Pm) Manifests() map[string]util.FileValidator {
	return map[string]util.FileValidator{}
}
