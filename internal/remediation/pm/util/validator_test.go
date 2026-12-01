package util

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateJSONObject(t *testing.T) {
	assert.NoError(t, ValidateJSONObject([]byte("{\n  \"a\": {\"b\": [1]}\n}\n")))

	for _, content := range []string{"{not json", "[]", "null", `{"a": 1} trailing`, `{"a": 1}{}`, ""} {
		assert.ErrorIs(t, ValidateJSONObject([]byte(content)), ErrInvalidFormat, content)
	}
}

func TestValidateYAMLMapping(t *testing.T) {
	assert.NoError(t, ValidateYAMLMapping([]byte("lockfileVersion: '9.0'\npackages:\n  a: {}\n")))

	for _, content := range []string{"a: [", "- a\n- b\n", "just text", ""} {
		assert.ErrorIs(t, ValidateYAMLMapping([]byte(content)), ErrInvalidFormat, content)
	}
}
