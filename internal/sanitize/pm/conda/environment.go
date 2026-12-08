package conda

import (
	"strings"

	"github.com/debricked/cli/internal/sanitize/pm/util"
	"gopkg.in/yaml.v3"
)

// sanitizeEnvironment keeps only the dependencies list. Name, channels, prefix and variables are
// removed: they hold local paths, private hosts and project names.
func sanitizeEnvironment(content []byte, context *util.FileContext) ([]byte, error) {
	root, err := util.ParseYAMLMapping(content)
	if err != nil {
		return nil, err
	}
	dependencies := util.YAMLValue(root, "dependencies")
	if dependencies == nil || dependencies.Kind != yaml.SequenceNode {
		return nil, util.ErrInvalidFormat
	}

	sanitizedDependencies := []any{}
	for _, dependency := range dependencies.Content {
		if spec, isString := util.YAMLString(dependency); isString {
			if sanitized, ok := sanitizeMatchSpec(spec, context); ok {
				sanitizedDependencies = append(sanitizedDependencies, sanitized)
			}

			continue
		}
		pip := util.YAMLValue(dependency, "pip")
		if pip == nil || pip.Kind != yaml.SequenceNode {
			continue
		}
		pipDependencies := []any{}
		for _, requirement := range pip.Content {
			if value, isString := util.YAMLString(requirement); isString {
				if sanitized, ok := sanitizePipRequirement(value); ok {
					pipDependencies = append(pipDependencies, sanitized)
				}
			}
		}
		pipEntry := util.NewOrderedObject()
		pipEntry.Set("pip", pipDependencies)
		sanitizedDependencies = append(sanitizedDependencies, pipEntry)
	}

	sanitized := util.NewOrderedObject()
	sanitized.Set("dependencies", sanitizedDependencies)

	return util.EncodeYAML(sanitized), nil
}

// sanitizeMatchSpec drops a spec the backend can't name, such as a package URL or a local path.
func sanitizeMatchSpec(spec string, context *util.FileContext) (string, bool) {
	channel, rest, hasChannel := strings.Cut(strings.TrimSpace(spec), "::")
	if !hasChannel {
		rest = channel
	}
	name, constraint, ok := splitSpec(rest)
	if !ok {
		return "", false
	}
	sanitized := name
	if condaConstraintRegex.MatchString(constraint) {
		sanitized += constraint
	}
	if hasChannel {
		sanitized = maskChannel(strings.TrimSpace(channel), context) + "::" + sanitized
	}

	return sanitized, true
}

// sanitizePipRequirement drops options, editable installs and URLs, and keeps a name whose
// constraint points at a direct reference.
func sanitizePipRequirement(requirement string) (string, bool) {
	name, constraint, ok := splitSpec(requirement)
	if !ok {
		return "", false
	}
	if pipConstraintRegex.MatchString(constraint) {
		return name + constraint, true
	}

	return name, true
}
