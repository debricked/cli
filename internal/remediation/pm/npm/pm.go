package npm

import "github.com/debricked/cli/internal/remediation/pm/util"

const Name = "npm"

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
		"package-lock.json":   util.ValidateJSONObject,
		"npm-shrinkwrap.json": util.ValidateJSONObject,
	}
}

func (Pm) Manifests() map[string]util.FileValidator {
	return map[string]util.FileValidator{
		// package.json is listed once, here, although yarn and pnpm projects use it too.
		"package.json": util.ValidateJSONObject,
	}
}
