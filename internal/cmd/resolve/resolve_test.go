package resolve

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/debricked/cli/internal/file"
	"github.com/debricked/cli/internal/file/testdata"
	"github.com/debricked/cli/internal/resolution"
	resolveTestdata "github.com/debricked/cli/internal/resolution/testdata"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewResolveCmd(t *testing.T) {
	var resolver resolution.IResolver
	cmd := NewResolveCmd(resolver)

	commands := cmd.Commands()
	nbrOfCommands := 0
	assert.Len(t, commands, nbrOfCommands)

	flags := cmd.Flags()
	flagAssertions := map[string]string{}
	for name, shorthand := range flagAssertions {
		flag := flags.Lookup(name)
		assert.NotNil(t, flag)
		assert.Equal(t, shorthand, flag.Shorthand)
	}

	var flagKeys = []string{
		ExclusionFlag,
	}
	viperKeys := viper.AllKeys()
	for _, flagKey := range flagKeys {
		match := false
		for _, key := range viperKeys {
			if key == flagKey {
				match = true
			}
		}
		assert.Truef(t, match, "failed to assert that flag was present: "+flagKey)
	}

}

func TestRunE(t *testing.T) {
	f := testdata.NewFinderMock()
	r := &resolveTestdata.ResolverMock{}
	groups := file.Groups{}
	groups.Add(file.Group{})
	f.SetGetGroupsReturnMock(groups, nil)
	runE := RunE(r)

	err := runE(nil, []string{"."})

	assert.NoError(t, err)
}

func TestRunEUsesConfigExclusions(t *testing.T) {
	viper.Reset()
	defer viper.Reset()
	viper.Set(ExclusionFlag, []string{"**/cli/**"})
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "debricked-config.yaml"),
		[]byte("exclusions: ['**/generated/**']\n"), 0600))
	r := &resolveTestdata.ResolverMock{}
	require.NoError(t, RunE(r)(nil, []string{root}))
	options, ok := r.Options.(resolution.DebrickedOptions)
	require.True(t, ok)
	assert.Equal(t, []string{"**/cli/**", "**/generated/**"}, options.Exclusions)
}

func TestRunENoPath(t *testing.T) {
	f := testdata.NewFinderMock()
	r := &resolveTestdata.ResolverMock{}
	groups := file.Groups{}
	groups.Add(file.Group{})
	f.SetGetGroupsReturnMock(groups, nil)
	runE := RunE(r)

	err := runE(nil, []string{})

	assert.NoError(t, err)
}

func TestRunENoFiles(t *testing.T) {
	f := testdata.NewFinderMock()
	r := &resolveTestdata.ResolverMock{}
	groups := file.Groups{}
	groups.Add(file.Group{})
	f.SetGetGroupsReturnMock(groups, nil)
	exclusions = []string{}
	runE := RunE(r)

	err := runE(nil, []string{"."})

	assert.NoError(t, err)
}

func TestRunEError(t *testing.T) {
	r := &resolveTestdata.ResolverMock{}
	errorAssertion := errors.New("finder-error")
	r.Err = errorAssertion
	runE := RunE(r)
	err := runE(nil, []string{"."})

	assert.EqualError(t, err, "finder-error", "error doesn't match expected")
}

func TestRunEErrorInvalidStrictness(t *testing.T) {
	r := &resolveTestdata.ResolverMock{}
	resolutionStrictness = 123
	runE := RunE(r)
	err := runE(nil, []string{"."})

	assert.EqualError(t, err, "invalid strictness level: 123", "error doesn't match expected")
}
