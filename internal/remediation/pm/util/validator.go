// Package util holds what the remediation package managers share for validating updated files.
package util

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"

	"gopkg.in/yaml.v3"
)

var ErrInvalidFormat = errors.New("content is not valid for this file type")

// FileValidator checks that an updated dependency file can still be parsed.
type FileValidator func(content []byte) error

// ValidateJSONObject accepts a single JSON object and nothing after it.
func ValidateJSONObject(content []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(content))
	var object map[string]any
	if err := decoder.Decode(&object); err != nil || object == nil {
		return ErrInvalidFormat
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return ErrInvalidFormat
	}

	return nil
}

// ValidateYAMLMapping accepts a YAML document whose top level is a mapping.
func ValidateYAMLMapping(content []byte) error {
	var document map[string]any
	if err := yaml.Unmarshal(content, &document); err != nil || document == nil {
		return ErrInvalidFormat
	}

	return nil
}
