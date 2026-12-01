package npm

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewPm(t *testing.T) {
	pm := NewPm()

	assert.Equal(t, Name, pm.Name())
	assert.Len(t, pm.LockFiles(), 2)
	assert.Contains(t, pm.LockFiles(), "package-lock.json")
	assert.Contains(t, pm.LockFiles(), "npm-shrinkwrap.json")
	assert.Contains(t, pm.Manifests(), "package.json")
}
