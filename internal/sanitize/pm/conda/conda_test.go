package conda

import (
	"testing"

	"github.com/debricked/cli/internal/sanitize/pm/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// #nosec G101 -- fake credentials, the test checks they are removed
const environmentBefore = `name: acme-secret-project
prefix: /home/alice/miniconda3/envs/acme
channels:
  - https://conda.acme.internal/private
  - conda-forge
variables:
  API_TOKEN: s3cr3t
dependencies:
  - python=3.11
  - numpy>=1.26
  - conda-forge::scipy 1.11.*
  - acme-private::acme-core=2.0
  - https://conda.acme.internal/private/linux-64/acme-tool-1.0-0.conda
  - pandas[url=https://conda.acme.internal/pandas.conda]
  - pip
  - pip:
      - requests==2.31.0
      - httpx[http2]>=0.27
      - acme-lib @ git+https://token@git.acme.internal/acme/lib.git
      - -e ../local-package
      - --extra-index-url https://user:pass@pypi.acme.internal/simple
      - git+https://git.acme.internal/acme/other.git
      - ./wheels/acme-1.0-py3-none-any.whl
`

const environmentAfter = `dependencies:
  - 'python=3.11'
  - 'numpy>=1.26'
  - 'conda-forge::scipy 1.11.*'
  - 'debricked-redacted-project-1::acme-core=2.0'
  - pandas
  - pip
  - pip:
      - 'requests==2.31.0'
      - 'httpx[http2]>=0.27'
      - acme-lib
`

const condaLockBefore = `version: 1
metadata:
  content_hash:
    linux-64: abc
  channels:
    - url: https://user:pass@conda.acme.internal/private
  platforms:
    - linux-64
  sources:
    - /home/alice/acme/environment.yml
package:
  - name: numpy
    version: 1.26.4
    manager: conda
    platform: linux-64
    dependencies:
      python: '>=3.11,<3.12.0a0'
    url: https://conda.anaconda.org/conda-forge/linux-64/numpy-1.26.4-py311h64a7726_0.conda
    hash:
      md5: aaaa
    category: main
    optional: false
  - name: acme-core
    version: 2.0.0
    manager: conda
    platform: linux-64
    dependencies:
      numpy: ''
    url: https://conda.anaconda.org/t/tk-123-secret/acme-private/linux-64/acme-core-2.0.0-h0_0.tar.bz2?token=x
    category: acme-extra
  - name: acme-tool
    version: 1.0.0
    manager: conda
    platform: noarch
    dependencies: {}
    url: https://user:pass@conda.acme.internal/conda-forge/noarch/acme-tool-1.0.0-pyh_0.conda
    build: pyh_0
  - name: requests
    version: 2.31.0
    manager: pip
    platform: linux-64
    dependencies:
      acme-lib: '@ git+https://git.acme.internal/acme/lib.git'
    url: https://files.pythonhosted.org/packages/requests-2.31.0-py3-none-any.whl?sig=1
  - name: acme-lib
    version: 0.1.0
    manager: pip
    platform: linux-64
    dependencies: {}
    url: git+https://token@git.acme.internal/acme/lib.git@abc
`

const condaLockAfter = `version: 1
package:
  - name: numpy
    version: 1.26.4
    manager: conda
    platform: linux-64
    dependencies:
      python: '>=3.11,<3.12.0a0'
    url: 'https://conda.anaconda.org/conda-forge/linux-64/numpy-1.26.4-py311h64a7726_0.conda'
    category: main
  - name: acme-core
    version: 2.0.0
    manager: conda
    platform: linux-64
    dependencies:
      numpy: ''
    url: 'https://conda.anaconda.org/debricked-redacted-project-1/linux-64/acme-core-2.0.0-h0_0.tar.bz2'
    category: dev
  - name: acme-tool
    version: 1.0.0
    manager: conda
    platform: noarch
    dependencies: {}
    url: 'https://redacted.invalid/debricked-redacted-project-2/noarch/acme-tool-1.0.0-pyh_0.conda'
    category: main
    build: pyh_0
  - name: requests
    version: 2.31.0
    manager: pip
    platform: linux-64
    dependencies:
      acme-lib: '*'
    url: 'https://files.pythonhosted.org/packages/requests-2.31.0-py3-none-any.whl'
    category: main
  - name: acme-lib
    version: 0.1.0
    manager: pip
    platform: linux-64
    dependencies: {}
    url: 'https://redacted.invalid/redacted.tgz'
    category: main
`

func newContext() (*util.Placeholders, *util.FileContext) {
	placeholders := &util.Placeholders{}

	return placeholders, util.NewFileContext(util.NewProjectScope(placeholders, 1), "conda-lock.yml")
}

func TestSanitizeEnvironment(t *testing.T) {
	placeholders, context := newContext()

	sanitized, err := sanitizeEnvironment([]byte(environmentBefore), context)

	require.NoError(t, err)
	assert.Equal(t, environmentAfter, string(sanitized))
	assert.Equal(t, []util.MapEntry{
		{Placeholder: "debricked-redacted-project-1", Name: "acme-private", Path: "conda-lock.yml"},
	}, placeholders.Entries())
	assertValidYAML(t, sanitized)
}

func TestSanitizeEnvironmentInvalid(t *testing.T) {
	_, context := newContext()
	for _, content := range []string{"name: x\n", "dependencies: numpy\n", "- a\n", ""} {
		_, err := sanitizeEnvironment([]byte(content), context)
		assert.ErrorIs(t, err, util.ErrInvalidFormat, content)
	}
}

func TestSanitizeCondaLock(t *testing.T) {
	placeholders, context := newContext()

	sanitized, err := sanitizeCondaLock([]byte(condaLockBefore), context)

	require.NoError(t, err)
	assert.Equal(t, condaLockAfter, string(sanitized))
	assert.Equal(t, []util.MapEntry{
		{Placeholder: "debricked-redacted-project-1", Name: "acme-private", Path: "conda-lock.yml"},
		{Placeholder: "debricked-redacted-project-2", Name: "conda-forge", Path: "conda-lock.yml"},
	}, placeholders.Entries())
	assertValidYAML(t, sanitized)
	for _, secret := range []string{"secret", "pass", "acme.internal", "alice", "token", "sig="} {
		assert.NotContains(t, string(sanitized), secret)
	}
}

func TestSanitizeCondaLockSharesPlaceholdersWithEnvironment(t *testing.T) {
	placeholders, context := newContext()

	_, err := sanitizeCondaLock([]byte(condaLockBefore), context)
	require.NoError(t, err)
	_, err = sanitizeEnvironment([]byte(environmentBefore), context)
	require.NoError(t, err)

	assert.Len(t, placeholders.Entries(), 2)
}

func TestSanitizeCondaLockUnsupportedVersion(t *testing.T) {
	_, context := newContext()
	for _, content := range []string{"version: 2\npackage: []\n", "package: []\n"} {
		_, err := sanitizeCondaLock([]byte(content), context)
		assert.ErrorIs(t, err, util.ErrUnsupportedVersion, content)
	}
}

func TestSanitizeCondaLockInvalid(t *testing.T) {
	_, context := newContext()
	valid := "  - name: a\n    version: 1.0.0\n    manager: conda\n    platform: linux-64\n    url: https://conda.anaconda.org/c/linux-64/a-1.0.0-0.conda\n"
	cases := map[string]string{
		"no package list":       "version: 1\npackage: {}\n",
		"no dependencies":       "version: 1\npackage:\n" + valid,
		"unknown manager":       "version: 1\npackage:\n" + valid[:len(valid)-1] + "\n    dependencies: {}\n" + "  - name: b\n    version: 1.0.0\n    manager: npm\n    platform: linux-64\n    url: x\n    dependencies: {}\n",
		"bad dependency name":   "version: 1\npackage:\n" + valid + "    dependencies:\n      'a/b': '1'\n",
		"non-string constraint": "version: 1\npackage:\n" + valid + "    dependencies:\n      b: [1]\n",
		"bad platform":          "version: 1\npackage:\n  - name: a\n    version: 1.0.0\n    manager: conda\n    platform: ../x\n    url: x\n    dependencies: {}\n",
	}
	for name, content := range cases {
		_, err := sanitizeCondaLock([]byte(content), context)
		assert.ErrorIs(t, err, util.ErrInvalidFormat, name)
	}
}

func TestMaskCondaURL(t *testing.T) {
	_, context := newContext()
	cases := map[string]string{
		"https://repo.anaconda.com/pkgs/main/linux-64/a-1.0.0-0.conda":   "https://repo.anaconda.com/pkgs/main/linux-64/a-1.0.0-0.conda",
		"https://conda.anaconda.org/conda-forge/noarch/../../../etc/x":   "https://redacted.invalid/a-1.0.0.conda",
		"file:///home/alice/channel/linux-64/a-1.0.0-0.conda":            "https://redacted.invalid/debricked-redacted-project-1/linux-64/a-1.0.0-0.conda",
		"https://conda.anaconda.org/linux-64/a-1.0.0-0.conda":            "https://conda.anaconda.org/linux-64/a-1.0.0-0.conda",
		"https://conda.anaconda.org/conda-forge/linux-64/private%2Fname": "https://redacted.invalid/a-1.0.0.conda",
	}
	for input, expected := range cases {
		assert.Equal(t, expected, maskCondaURL(input, "a", "1.0.0", context), input)
	}
}

func TestPmFileNames(t *testing.T) {
	pm := NewPm()
	assert.Equal(t, Name, pm.Name())
	assert.Len(t, pm.LockFiles(), 4)
	assert.Len(t, pm.Manifests(), 2)
}

func assertValidYAML(t *testing.T, content []byte) {
	t.Helper()
	var decoded map[string]any
	require.NoError(t, yaml.Unmarshal(content, &decoded))
}
