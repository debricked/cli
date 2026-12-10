package conda

import (
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
)

type execPathMock struct{}

func (execPathMock) LookPath(file string) (string, error) {
	return "/usr/bin/" + file, nil
}

func TestName(t *testing.T) {
	assert.Equal(t, Name, NewPm().Name())
}

func TestManifests(t *testing.T) {
	manifests := NewPm().Manifests()
	assert.Len(t, manifests, 1)
	regex := regexp.MustCompile(manifests[0])

	for _, name := range []string{"environment.yml", "environment.yaml"} {
		assert.Truef(t, regex.MatchString(name), "expected %s to match", name)
	}
	for _, name := range []string{"conda-lock.yml", "my-environment.yml", "environment.yml.bak"} {
		assert.Falsef(t, regex.MatchString(name), "expected %s not to match", name)
	}
}

func TestMakeLockCmd(t *testing.T) {
	factory := CmdFactory{execPath: execPathMock{}}
	manifest := filepath.Join("project", "ml", "environment.yaml")

	cmd, err := factory.MakeLockCmd(manifest)

	assert.NoError(t, err)
	assert.Equal(t, "/usr/bin/conda-lock", cmd.Path)
	assert.Equal(t, []string{"conda-lock", "lock", "--file", "environment.yaml", "--lockfile", "conda-lock.yml"}, cmd.Args)
	assert.Equal(t, filepath.Join("project", "ml"), cmd.Dir)
}

func TestNewStrategy(t *testing.T) {
	files := []string{"environment.yml"}
	strategy := NewStrategy(files)
	assert.Equal(t, files, strategy.files)
}

func TestInvoke(t *testing.T) {
	jobs, err := NewStrategy([]string{"a/environment.yml", "b/environment.yaml"}).Invoke()
	assert.NoError(t, err)
	assert.Len(t, jobs, 2)
	assert.Equal(t, "a/environment.yml", jobs[0].GetFile())
}
