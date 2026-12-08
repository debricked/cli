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

// lockPackage holds the fields of a conda-lock package entry that the sanitized copy keeps.
type lockPackage struct {
	name, version, manager, platform, url string
	dependencies                          *yaml.Node
}

func sanitizeLockPackage(entry *yaml.Node, context *util.FileContext) (*util.OrderedObject, error) {
	pkg, err := readLockPackage(entry)
	if err != nil {
		return nil, err
	}
	version := util.MaskValue(pkg.version)

	sanitizedDependencies, err := sanitizeLockDependencies(pkg.dependencies)
	if err != nil {
		return nil, err
	}

	sanitized := util.NewOrderedObject()
	sanitized.Set("name", pkg.name)
	sanitized.Set("version", version)
	sanitized.Set("manager", pkg.manager)
	sanitized.Set("platform", pkg.platform)
	sanitized.Set("dependencies", sanitizedDependencies)
	sanitized.Set("url", maskPackageURL(pkg, version, context))
	sanitized.Set("category", lockCategory(entry))
	if build, isString := util.YAMLString(util.YAMLValue(entry, "build")); isString && buildRegex.MatchString(build) {
		sanitized.Set("build", build)
	}

	return sanitized, nil
}

// readLockPackage reads the fields the backend needs and rejects an entry missing any of them.
func readLockPackage(entry *yaml.Node) (lockPackage, error) {
	if entry.Kind != yaml.MappingNode {
		return lockPackage{}, util.ErrInvalidFormat
	}
	var pkg lockPackage
	var hasName, hasVersion, hasURL bool
	pkg.name, hasName = util.YAMLString(util.YAMLValue(entry, "name"))
	pkg.version, hasVersion = util.YAMLString(util.YAMLValue(entry, "version"))
	pkg.url, hasURL = util.YAMLString(util.YAMLValue(entry, "url"))
	pkg.manager, _ = util.YAMLString(util.YAMLValue(entry, "manager"))
	pkg.platform, _ = util.YAMLString(util.YAMLValue(entry, "platform"))
	pkg.dependencies = util.YAMLValue(entry, "dependencies")

	if !hasName || !hasVersion || !hasURL || !packageNameRegex.MatchString(pkg.name) {
		return lockPackage{}, util.ErrInvalidFormat
	}
	if !isKnownManager(pkg.manager) || !platformRegex.MatchString(pkg.platform) {
		return lockPackage{}, util.ErrInvalidFormat
	}
	if pkg.dependencies == nil || pkg.dependencies.Kind != yaml.MappingNode {
		return lockPackage{}, util.ErrInvalidFormat
	}

	return pkg, nil
}

func isKnownManager(manager string) bool {
	return manager == managerConda || manager == managerPip
}

// sanitizeLockDependencies keeps dependency names and replaces any constraint that isn't a plain
// version with "*".
func sanitizeLockDependencies(dependencies *yaml.Node) (*util.OrderedObject, error) {
	sanitized := util.NewOrderedObject()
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
		sanitized.Set(dependency, value)
	})
	if err != nil {
		return nil, err
	}

	return sanitized, nil
}

func maskPackageURL(pkg lockPackage, version string, context *util.FileContext) string {
	if pkg.manager == managerConda {
		return maskCondaURL(pkg.url, pkg.name, version, context)
	}

	return maskPipURL(pkg.url)
}

// lockCategory keeps "main" and turns every other category into "dev": the backend only tells
// main from the rest, and other category names can name private extras.
func lockCategory(entry *yaml.Node) string {
	if category, _ := util.YAMLString(util.YAMLValue(entry, "category")); category == "main" || category == "" {
		return "main"
	}

	return "dev"
}

// maskCondaURL keeps the channel/platform/filename layout the backend reads the channel and build
// from. Credentials, tokens and query strings are dropped, and a private host or channel is masked.
func maskCondaURL(rawURL, name, version string, context *util.FileContext) string {
	fallbackFilename := name + "-" + version + ".conda"
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "https://" + maskedHost + "/" + fallbackFilename
	}

	channel, platform, filename, ok := splitCondaURLPath(parsed.Path, fallbackFilename)
	if !ok {
		return "https://" + maskedHost + "/" + filename
	}
	host, channel := maskCondaHostAndChannel(parsed, channel, context)

	return "https://" + path.Join(host, channel, platform, filename)
}

// splitCondaURLPath splits a conda package URL path into channel, platform and filename. ok is false
// when the path has no platform segment before the filename.
func splitCondaURLPath(urlPath, fallbackFilename string) (channel, platform, filename string, ok bool) {
	segments := strings.FieldsFunc(urlPath, func(r rune) bool { return r == '/' })
	// anaconda.org access tokens are passed as a /t/<token>/ prefix.
	if len(segments) >= 2 && segments[0] == "t" {
		segments = segments[2:]
	}

	filename = fallbackFilename
	if len(segments) > 0 && filenameRegex.MatchString(segments[len(segments)-1]) {
		filename = segments[len(segments)-1]
	}
	if len(segments) < 2 || !platformRegex.MatchString(segments[len(segments)-2]) {
		return "", "", filename, false
	}

	return strings.Join(segments[:len(segments)-2], "/"), segments[len(segments)-2], filename, true
}

// maskCondaHostAndChannel keeps a public host and public channel, and masks anything else.
func maskCondaHostAndChannel(parsed *url.URL, channel string, context *util.FileContext) (string, string) {
	publicHost := parsed.Scheme == "https" && parsed.User == nil && publicCondaHosts[parsed.Host]
	host := maskedHost
	if publicHost {
		host = parsed.Host
	}
	if channel != "" && (!publicHost || !publicChannels[channel]) {
		channel = context.ProjectPlaceholder(channel)
	}

	return host, channel
}

// maskPipURL keeps a public PyPI URL without its query, and masks any other source.
func maskPipURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || !publicPipHosts[parsed.Host] {
		return util.MaskedURL
	}

	return "https://" + parsed.Host + parsed.EscapedPath()
}
