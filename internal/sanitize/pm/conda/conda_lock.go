package conda

import (
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/debricked/cli/internal/sanitize/pm/util"
	"gopkg.in/yaml.v3"
)

const (
	maskedHost   = "redacted.invalid"
	managerConda = "conda"
	managerPip   = "pip"
)

var (
	platformRegex = regexp.MustCompile(`^(?:noarch|(?:linux|osx|win|zos|emscripten|wasi)-[A-Za-z0-9_-]+)$`)
	buildRegex    = regexp.MustCompile(`^[\w.+!-]*$`)
	filenameRegex = regexp.MustCompile(`^[\w.+!-]+(?:\.conda|\.tar\.bz2)$`)

	publicCondaHosts = map[string]bool{
		"conda.anaconda.org": true, "repo.anaconda.com": true, "conda.prefix.dev": true, "repo.prefix.dev": true,
	}
	publicPipHosts = map[string]bool{
		"files.pythonhosted.org": true, "pypi.org": true, "pypi.python.org": true,
	}
)

// sanitizeCondaLock keeps the fields the backend reads from each package. hash, optional and the
// metadata block are removed: metadata holds source paths and private channel URLs.
func sanitizeCondaLock(content []byte, context *util.FileContext) ([]byte, error) {
	root, err := util.ParseYAMLMapping(content)
	if err != nil {
		return nil, err
	}
	version, _ := util.YAMLString(util.YAMLValue(root, "version"))
	if version != "1" {
		return nil, util.ErrUnsupportedVersion
	}
	packages := util.YAMLValue(root, "package")
	if packages == nil || packages.Kind != yaml.SequenceNode {
		return nil, util.ErrInvalidFormat
	}

	sanitizedPackages := []any{}
	for _, entry := range packages.Content {
		sanitizedEntry, entryErr := sanitizeLockPackage(entry, context)
		if entryErr != nil {
			return nil, entryErr
		}
		sanitizedPackages = append(sanitizedPackages, sanitizedEntry)
	}

	sanitized := util.NewOrderedObject()
	sanitized.Set("version", util.RawYAMLScalar("1"))
	sanitized.Set("package", sanitizedPackages)

	return util.EncodeYAML(sanitized), nil
}

func sanitizeLockPackage(entry *yaml.Node, context *util.FileContext) (*util.OrderedObject, error) {
	if entry.Kind != yaml.MappingNode {
		return nil, util.ErrInvalidFormat
	}
	name, hasName := util.YAMLString(util.YAMLValue(entry, "name"))
	version, hasVersion := util.YAMLString(util.YAMLValue(entry, "version"))
	manager, _ := util.YAMLString(util.YAMLValue(entry, "manager"))
	platform, _ := util.YAMLString(util.YAMLValue(entry, "platform"))
	rawURL, hasURL := util.YAMLString(util.YAMLValue(entry, "url"))
	dependencies := util.YAMLValue(entry, "dependencies")
	if !hasName || !packageNameRegex.MatchString(name) || !hasVersion || !hasURL ||
		(manager != managerConda && manager != managerPip) || !platformRegex.MatchString(platform) ||
		dependencies == nil || dependencies.Kind != yaml.MappingNode {
		return nil, util.ErrInvalidFormat
	}
	version = util.MaskValue(version)

	sanitizedDependencies := util.NewOrderedObject()
	var err error
	util.ForEachYAMLPair(dependencies, func(dependency string, constraint *yaml.Node) {
		value, isString := util.YAMLString(constraint)
		if !isString || !packageNameRegex.MatchString(dependency) {
			err = util.ErrInvalidFormat

			return
		}
		if !util.IsPlainVersion(value) {
			value = "*"
		}
		sanitizedDependencies.Set(dependency, value)
	})
	if err != nil {
		return nil, err
	}

	sanitized := util.NewOrderedObject()
	sanitized.Set("name", name)
	sanitized.Set("version", version)
	sanitized.Set("manager", manager)
	sanitized.Set("platform", platform)
	sanitized.Set("dependencies", sanitizedDependencies)
	if manager == managerConda {
		sanitized.Set("url", maskCondaURL(rawURL, name, version, context))
	} else {
		sanitized.Set("url", maskPipURL(rawURL))
	}
	// The backend only tells main from the rest, and other category names can name private extras.
	if category, _ := util.YAMLString(util.YAMLValue(entry, "category")); category == "main" || category == "" {
		sanitized.Set("category", "main")
	} else {
		sanitized.Set("category", "dev")
	}
	if build, isString := util.YAMLString(util.YAMLValue(entry, "build")); isString && buildRegex.MatchString(build) {
		sanitized.Set("build", build)
	}

	return sanitized, nil
}

// maskCondaURL keeps the channel/platform/filename layout the backend reads the channel and build
// from. Credentials, tokens and query strings are dropped, and a private host or channel is masked.
func maskCondaURL(rawURL, name, version string, context *util.FileContext) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "https://" + maskedHost + "/" + name + "-" + version + ".conda"
	}

	segments := strings.FieldsFunc(parsed.Path, func(r rune) bool { return r == '/' })
	// anaconda.org access tokens are passed as a /t/<token>/ prefix.
	if len(segments) >= 2 && segments[0] == "t" {
		segments = segments[2:]
	}

	filename := name + "-" + version + ".conda"
	if len(segments) > 0 && filenameRegex.MatchString(segments[len(segments)-1]) {
		filename = segments[len(segments)-1]
	}
	if len(segments) < 2 || !platformRegex.MatchString(segments[len(segments)-2]) {
		return "https://" + maskedHost + "/" + filename
	}

	platform := segments[len(segments)-2]
	channel := strings.Join(segments[:len(segments)-2], "/")
	publicHost := parsed.Scheme == "https" && parsed.User == nil && publicCondaHosts[parsed.Host]
	host := maskedHost
	if publicHost {
		host = parsed.Host
	}
	if channel != "" && (!publicHost || !publicChannels[channel]) {
		channel = context.ProjectPlaceholder(channel)
	}

	return "https://" + path.Join(host, channel, platform, filename)
}

// maskPipURL keeps a public PyPI URL without its query, and masks any other source.
func maskPipURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || !publicPipHosts[parsed.Host] {
		return util.MaskedURL
	}

	return "https://" + parsed.Host + parsed.EscapedPath()
}
