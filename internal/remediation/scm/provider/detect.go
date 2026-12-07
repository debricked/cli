package provider

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const (
	Auto      = "auto"
	supported = "github, gitlab, azure-devops, bitbucket or bitbucket-server"
)

var (
	ErrUnknownProvider = errors.New("could not tell which SCM hosts the repository")
	ErrNoToken         = errors.New("no SCM token found")
	errNoAPIURL        = fmt.Errorf("%w. The git remote URL could not be read: set --scm-api-url", ErrUnknownProvider)
)

// Config describes how to reach the SCM. Every field is optional except RemoteURL.
type Config struct {
	// Provider is auto, github, gitlab, azure-devops, bitbucket or bitbucket-server.
	Provider string
	APIURL   string
	Token    string
	// RemoteURL is the URL of the git remote the branch is pushed to.
	RemoteURL string
	// Repository is the repository path (e.g. owner/name) to use if it cannot be read from the
	// remote URL or the CI environment.
	Repository string
	// Getenv reads environment variables. Nil means no environment.
	Getenv func(string) string
}

func (c Config) env(key string) string {
	if c.Getenv == nil {
		return ""
	}

	return c.Getenv(key)
}

// target is where a provider's API and repository were detected to be, and how to reach them.
type target struct {
	apiURL     string
	repository string
	// repositoryForm, if set, is the two-part form the repository path must have.
	repositoryForm string
	// tokenEnv are the environment variables the token is read from, after Config.Token.
	tokenEnv  []string
	tokenHint string
	create    func(apiURL string, repository string, token string) IProvider
}

// Detect picks the provider from, in order: the Provider and APIURL fields, the CI environment,
// and the git remote.
func Detect(config Config) (IProvider, error) {
	host, path, err := parseRemote(config.RemoteURL)
	if err != nil {
		host, path = "", ""
	}

	name := strings.ToLower(config.Provider)
	if name == "" || name == Auto {
		name = detectName(config, host, path)
	}

	var t target
	switch name {
	case GitHubName:
		t = gitHubTarget(config, host, path)
	case GitLabName:
		t = gitLabTarget(config, host, path)
	case AzureDevOpsName:
		t = azureDevOpsTarget(config, host, path)
	case BitbucketName:
		t = bitbucketTarget(config, path)
	case BitbucketServerName:
		t = bitbucketServerTarget(host, path)
	case "":
		return nil, fmt.Errorf("%w (%s). Set --scm-provider (%s) and --scm-api-url", ErrUnknownProvider, host, supported)
	default:
		return nil, fmt.Errorf("unsupported SCM provider %q. Supported: %s", config.Provider, supported)
	}

	apiURL := firstSet(config.APIURL, t.apiURL)
	if apiURL == "" {
		return nil, errNoAPIURL
	}
	repository := firstSet(t.repository, config.Repository)
	if repository == "" {
		return nil, errors.New("could not read the repository path from the git remote")
	}
	if t.repositoryForm != "" && strings.Count(repository, "/") != 1 {
		return nil, fmt.Errorf("invalid repository path %q for %s. Expected %s", repository, name, t.repositoryForm)
	}

	token := config.Token
	for _, key := range t.tokenEnv {
		token = firstSet(token, config.env(key))
	}
	if token == "" {
		sources := append([]string{"--scm-token", "DEBRICKED_SCM_TOKEN"}, t.tokenEnv...)

		return nil, fmt.Errorf(
			"%w. Set %s or %s.%s",
			ErrNoToken,
			strings.Join(sources[:len(sources)-1], ", "),
			sources[len(sources)-1],
			t.tokenHint,
		)
	}

	return t.create(apiURL, repository, token), nil
}

func detectName(config Config, host string, path string) string {
	switch {
	case config.env("GITHUB_ACTIONS") == "true":
		return GitHubName
	case config.env("GITLAB_CI") == "true":
		return GitLabName
	case config.env("BITBUCKET_BUILD_NUMBER") != "":
		return BitbucketName
	case isAzurePipelines(config):
		return AzureDevOpsName
	case host == "github.com":
		return GitHubName
	case host == "gitlab.com", strings.HasPrefix(host, "gitlab."):
		return GitLabName
	case host == "bitbucket.org":
		return BitbucketName
	case host == "dev.azure.com", host == "ssh.dev.azure.com", strings.HasSuffix(host, ".visualstudio.com"):
		return AzureDevOpsName
	case strings.HasPrefix(host, "bitbucket."):
		return BitbucketServerName
	}

	if host == "" {
		return ""
	}
	if _, repository := azureDevOpsLocation(host, path); repository != "" {
		return AzureDevOpsName
	}
	if segments := strings.Split(path, "/"); len(segments) >= 3 && segments[len(segments)-3] == "scm" {
		return BitbucketServerName
	}

	return ""
}

func gitHubTarget(config Config, host string, path string) target {
	t := target{
		repository: path,
		tokenEnv:   []string{"GITHUB_TOKEN", "GH_TOKEN"},
		create:     func(apiURL, repository, token string) IProvider { return NewGitHub(apiURL, repository, token) },
	}
	inActions := config.env("GITHUB_ACTIONS") == "true"
	switch {
	case inActions && config.env("GITHUB_API_URL") != "":
		t.apiURL = config.env("GITHUB_API_URL")
	case host == "github.com":
		t.apiURL = "https://api.github.com"
	case host != "":
		t.apiURL = "https://" + host + "/api/v3"
	}
	if inActions && config.env("GITHUB_REPOSITORY") != "" {
		t.repository = config.env("GITHUB_REPOSITORY")
	}

	return t
}

func gitLabTarget(config Config, host string, path string) target {
	t := target{
		repository: path,
		tokenEnv:   []string{"GITLAB_TOKEN"},
		create:     func(apiURL, repository, token string) IProvider { return NewGitLab(apiURL, repository, token) },
	}
	inCI := config.env("GITLAB_CI") == "true"
	switch {
	case inCI && config.env("CI_API_V4_URL") != "":
		t.apiURL = config.env("CI_API_V4_URL")
	case host != "":
		t.apiURL = "https://" + host + "/api/v4"
	}
	if inCI && config.env("CI_PROJECT_PATH") != "" {
		t.repository = config.env("CI_PROJECT_PATH")
	}
	if config.env("CI_JOB_TOKEN") != "" {
		t.tokenHint = " CI_JOB_TOKEN cannot open merge requests: use a project or personal access token with the api scope"
	}

	return t
}

func azureDevOpsTarget(config Config, host string, path string) target {
	t := target{
		repositoryForm: "project/repository",
		tokenEnv:       []string{"AZURE_DEVOPS_EXT_PAT", "SYSTEM_ACCESSTOKEN"},
		create:         func(apiURL, repository, token string) IProvider { return NewAzureDevOps(apiURL, repository, token) },
	}
	t.apiURL, t.repository = azureDevOpsLocation(host, path)
	if isAzurePipelines(config) {
		if t.repository == "" && config.env("SYSTEM_TEAMPROJECT") != "" && config.env("BUILD_REPOSITORY_NAME") != "" {
			t.repository = config.env("SYSTEM_TEAMPROJECT") + "/" + config.env("BUILD_REPOSITORY_NAME")
		}
		if t.apiURL == "" {
			t.apiURL = strings.TrimSuffix(config.env("SYSTEM_COLLECTIONURI"), "/")
		}
		t.tokenHint = " System.AccessToken must be mapped explicitly: env: { SYSTEM_ACCESSTOKEN: $(System.AccessToken) }"
	}

	return t
}

func bitbucketTarget(config Config, path string) target {
	t := target{
		apiURL:         bitbucketAPIURL,
		repository:     path,
		repositoryForm: "workspace/repository",
		tokenEnv:       []string{"BITBUCKET_TOKEN"},
		create:         func(apiURL, repository, token string) IProvider { return NewBitbucket(apiURL, repository, token) },
	}
	if config.env("BITBUCKET_BUILD_NUMBER") != "" && config.env("BITBUCKET_REPO_FULL_NAME") != "" {
		t.repository = config.env("BITBUCKET_REPO_FULL_NAME")
	}

	return t
}

func bitbucketServerTarget(host string, path string) target {
	t := target{
		repositoryForm: "PROJECT/repository",
		tokenEnv:       []string{"BITBUCKET_TOKEN"},
		create:         func(apiURL, repository, token string) IProvider { return NewBitbucketServer(apiURL, repository, token) },
	}
	if host == "" {
		return t
	}
	// HTTPS remotes are https://host[/context]/scm/PROJECT/repo, SSH ones ssh://host:port/PROJECT/repo.
	segments := strings.Split(path, "/")
	if n := len(segments); n >= 3 && segments[n-3] == "scm" {
		t.apiURL = "https://" + strings.Join(append([]string{host}, segments[:n-3]...), "/") + "/rest/api/latest"
		t.repository = segments[n-2] + "/" + segments[n-1]
	} else {
		t.apiURL = "https://" + host + "/rest/api/latest"
		t.repository = path
	}

	return t
}

// isAzurePipelines tells if this runs in Azure Pipelines for an Azure Repos repository.
func isAzurePipelines(config Config) bool {
	return strings.EqualFold(config.env("TF_BUILD"), "true") && config.env("BUILD_REPOSITORY_PROVIDER") == "TfsGit"
}

// azureDevOpsLocation reads the collection URL and "project/repository" from an Azure DevOps remote
// path: v3/org/project/repo over SSH, or [collection/]project/_git/repo otherwise.
func azureDevOpsLocation(host string, path string) (string, string) {
	segments := strings.Split(path, "/")
	n := len(segments)
	switch {
	case host == "":
		return "", ""
	case n == 4 && segments[0] == "v3" && (host == "ssh.dev.azure.com" || strings.HasSuffix(host, ".visualstudio.com")):
		return "https://dev.azure.com/" + segments[1], segments[2] + "/" + segments[3]
	case n >= 3 && segments[n-2] == "_git":
		return strings.Join(append([]string{"https://" + host}, segments[:n-3]...), "/"), segments[n-3] + "/" + segments[n-1]
	}

	return "", ""
}

var scpLikeRemote = regexp.MustCompile(`^(?:[^@/]+@)?([^:/]+):(.+)$`)

// parseRemote reads the host and the repository path from a git remote URL, in https, ssh or
// scp-like (git@host:path) form.
func parseRemote(remoteURL string) (string, string, error) {
	if remoteURL == "" {
		return "", "", errors.New("the repository has no git remote to push to")
	}

	host, path := "", ""
	if strings.Contains(remoteURL, "://") {
		// The error is not wrapped, as it would hold the URL and any credentials in it.
		parsed, err := url.Parse(remoteURL)
		if err != nil {
			return "", "", errors.New("failed to parse the git remote URL")
		}
		host, path = parsed.Hostname(), parsed.Path
	} else if matches := scpLikeRemote.FindStringSubmatch(remoteURL); matches != nil {
		host, path = matches[1], matches[2]
		// Decoded like the path of a URL, as Azure DevOps escapes spaces in scp-like remotes too.
		if unescaped, err := url.PathUnescape(path); err == nil {
			path = unescaped
		}
	}

	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || path == "" {
		return "", "", errors.New("failed to parse the git remote URL")
	}

	return strings.ToLower(host), path, nil
}

func firstSet(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}

	return ""
}
