package pm

import (
	"errors"
	"testing"

	"github.com/debricked/cli/internal/remediation/pm/util"
	"github.com/stretchr/testify/assert"
)

func TestPms(t *testing.T) {
	names := []string{}
	for _, packageManager := range Pms() {
		names = append(names, packageManager.Name())
	}

	assert.Equal(t, []string{"npm", "yarn", "pnpm"}, names)
}

func TestValidate(t *testing.T) {
	cases := map[string]struct {
		path    string
		content string
		err     error
	}{
		"valid package.json":        {"web/package.json", `{"a":1}`, nil},
		"broken package.json":       {"package.json", `{`, util.ErrInvalidFormat},
		"valid package-lock.json":   {"package-lock.json", `{"lockfileVersion":3}`, nil},
		"broken shrinkwrap":         {"npm-shrinkwrap.json", `[]`, util.ErrInvalidFormat},
		"valid pnpm lock":           {"pnpm-lock.yaml", "lockfileVersion: '9.0'\n", nil},
		"broken pnpm lock":          {"pnpm-lock.yaml", "a: [", util.ErrInvalidFormat},
		"yarn 1 lock":               {"yarn.lock", "lodash@^4.17.20:\n  version \"4.17.20\"\n", nil},
		"empty file":                {"yarn.lock", " \n", ErrEmptyFile},
		"file type of no pm":        {"go.mod", "module x\n", ErrUnsupportedFile},
		"pattern-like unknown name": {"package.json.bak", "{}", ErrUnsupportedFile},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := Validate(c.path, []byte(c.content))

			if c.err == nil {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, c.err)
			}
		})
	}
}

func TestValidatorForMatchesPatterns(t *testing.T) {
	errPattern := errors.New("pattern")
	validators := map[string]util.FileValidator{
		"*.csproj": func([]byte) error { return errPattern },
	}

	validator := validatorFor(validators, "src/App.csproj")

	assert.NotNil(t, validator)
	assert.ErrorIs(t, validator(nil), errPattern)
	assert.Nil(t, validatorFor(validators, "App.fsproj"))
}

func TestEcosystems(t *testing.T) {
	for _, ecosystem := range []string{"npm", "yarn", "pnpm", "NPM"} {
		assert.True(t, IsSupportedEcosystem(ecosystem), ecosystem)
		assert.True(t, IsManifestOf(ecosystem, "web/package.json"), ecosystem)
		assert.False(t, IsManifestOf(ecosystem, "package-lock.json"), "lock files are not manifests")
	}

	assert.False(t, IsSupportedEcosystem("maven"))
	assert.False(t, IsManifestOf("maven", "pom.xml"))
}

func TestIsLockFile(t *testing.T) {
	for _, lockFile := range []string{"package-lock.json", "web/npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml"} {
		assert.True(t, IsLockFile(lockFile), lockFile)
	}
	assert.False(t, IsLockFile("package.json"))
	assert.False(t, IsLockFile("Cargo.lock"))
}
