package yarn

import (
	"testing"

	"github.com/debricked/cli/internal/remediation/pm/util"
	"github.com/stretchr/testify/assert"
)

func TestNewPm(t *testing.T) {
	pm := NewPm()

	assert.Equal(t, Name, pm.Name())
	assert.Len(t, pm.LockFiles(), 1)
	assert.Contains(t, pm.LockFiles(), "yarn.lock")
	assert.Empty(t, pm.Manifests())
}

func TestValidateYarnLock(t *testing.T) {
	assert.NoError(t, validateYarnLock([]byte("lodash@^4.17.20:\n  version \"4.17.20\"\n")), "yarn 1")
	assert.NoError(t, validateYarnLock([]byte("__metadata:\n  version: 6\n\"lodash@npm:^4.17.20\":\n  version: 4.17.21\n")), "yarn 2+")

	assert.ErrorIs(t, validateYarnLock([]byte("__metadata:\n  version: [\n")), util.ErrInvalidFormat)
	assert.ErrorIs(t, validateYarnLock([]byte("  \n")), util.ErrInvalidFormat)
}
