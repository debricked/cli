package provider

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func envOf(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestDetect(t *testing.T) {
	cases := map[string]struct {
		config     Config
		name       string
		apiURL     string
		repository string
	}{
		"github https": {
			config: Config{RemoteURL: "https://github.com/org/web.git", Token: "t"},
			name:   GitHubName, apiURL: "https://api.github.com", repository: "org/web",
		},
		"github scp": {
			config: Config{RemoteURL: "git@github.com:org/web.git", Token: "t"},
			name:   GitHubName, apiURL: "https://api.github.com", repository: "org/web",
		},
		"github enterprise needs the provider": {
			config: Config{RemoteURL: "https://git.corp.example/org/web.git", Provider: "github", Token: "t"},
			name:   GitHubName, apiURL: "https://git.corp.example/api/v3", repository: "org/web",
		},
		"gitlab subgroup": {
			config: Config{RemoteURL: "https://gitlab.com/group/sub/web.git", Token: "t"},
			name:   GitLabName, apiURL: "https://gitlab.com/api/v4", repository: "group/sub/web",
		},
		"gitlab self-managed host": {
			config: Config{RemoteURL: "ssh://git@gitlab.corp.example:2222/group/web.git", Token: "t"},
			name:   GitLabName, apiURL: "https://gitlab.corp.example/api/v4", repository: "group/web",
		},
		"explicit api url": {
			config: Config{RemoteURL: "https://github.com/org/web", Token: "t", APIURL: "http://localhost:9999"},
			name:   GitHubName, apiURL: "http://localhost:9999", repository: "org/web",
		},
		"github actions": {
			config: Config{RemoteURL: "https://git.corp.example/x/y", Getenv: envOf(map[string]string{
				"GITHUB_ACTIONS": "true", "GITHUB_API_URL": "https://git.corp.example/api/v3",
				"GITHUB_REPOSITORY": "org/web", "GITHUB_TOKEN": "t",
			})},
			name: GitHubName, apiURL: "https://git.corp.example/api/v3", repository: "org/web",
		},
		"gitlab ci": {
			config: Config{RemoteURL: "https://gitlab-ci-token:xyz@git.corp.example/x/y.git", Getenv: envOf(map[string]string{
				"GITLAB_CI": "true", "CI_API_V4_URL": "https://git.corp.example/api/v4",
				"CI_PROJECT_PATH": "group/web", "GITLAB_TOKEN": "t",
			})},
			name: GitLabName, apiURL: "https://git.corp.example/api/v4", repository: "group/web",
		},
		"unreadable remote with explicit settings": {
			config: Config{RemoteURL: "/srv/git/web.git", Provider: "github", APIURL: "http://localhost:1", Repository: "org/web", Token: "t"},
			name:   GitHubName, apiURL: "http://localhost:1", repository: "org/web",
		},
		"azure devops https": {
			config: Config{RemoteURL: "https://org@dev.azure.com/org/My%20Project/_git/web", Token: "t"},
			name:   AzureDevOpsName, apiURL: "https://dev.azure.com/org", repository: "My Project/web",
		},
		"azure devops ssh": {
			config: Config{RemoteURL: "git@ssh.dev.azure.com:v3/org/My%20Project/web", Token: "t"},
			name:   AzureDevOpsName, apiURL: "https://dev.azure.com/org", repository: "My Project/web",
		},
		"azure devops visualstudio.com": {
			config: Config{RemoteURL: "https://org.visualstudio.com/DefaultCollection/project/_git/web", Token: "t"},
			name:   AzureDevOpsName, apiURL: "https://org.visualstudio.com/DefaultCollection", repository: "project/web",
		},
		"azure devops server": {
			config: Config{RemoteURL: "https://tfs.corp.example/tfs/Main/project/_git/web", Token: "t"},
			name:   AzureDevOpsName, apiURL: "https://tfs.corp.example/tfs/Main", repository: "project/web",
		},
		"azure pipelines": {
			config: Config{RemoteURL: "/agent/_work/1/s", Getenv: envOf(map[string]string{
				"TF_BUILD": "True", "BUILD_REPOSITORY_PROVIDER": "TfsGit", "SYSTEM_COLLECTIONURI": "https://dev.azure.com/org/",
				"SYSTEM_TEAMPROJECT": "project", "BUILD_REPOSITORY_NAME": "web", "SYSTEM_ACCESSTOKEN": "t",
			})},
			name: AzureDevOpsName, apiURL: "https://dev.azure.com/org", repository: "project/web",
		},
		"azure pipelines building a github repository": {
			config: Config{RemoteURL: "https://github.com/org/web", Getenv: envOf(map[string]string{
				"TF_BUILD": "True", "BUILD_REPOSITORY_PROVIDER": "GitHub", "GITHUB_TOKEN": "t",
			})},
			name: GitHubName, apiURL: "https://api.github.com", repository: "org/web",
		},
		"bitbucket cloud": {
			config: Config{RemoteURL: "git@bitbucket.org:team/web.git", Token: "t"},
			name:   BitbucketName, apiURL: "https://api.bitbucket.org/2.0", repository: "team/web",
		},
		"bitbucket pipelines": {
			config: Config{RemoteURL: "http://bitbucket.org/x/y", Getenv: envOf(map[string]string{
				"BITBUCKET_BUILD_NUMBER": "12", "BITBUCKET_REPO_FULL_NAME": "team/web", "BITBUCKET_TOKEN": "t",
			})},
			name: BitbucketName, apiURL: "https://api.bitbucket.org/2.0", repository: "team/web",
		},
		"bitbucket server https with context path": {
			config: Config{RemoteURL: "https://git.corp.example/bitbucket/scm/PROJ/web.git", Token: "t"},
			name:   BitbucketServerName, apiURL: "https://git.corp.example/bitbucket/rest/api/latest", repository: "PROJ/web",
		},
		"bitbucket server ssh": {
			config: Config{RemoteURL: "ssh://git@bitbucket.corp.example:7999/~alice/web.git", Token: "t"},
			name:   BitbucketServerName, apiURL: "https://bitbucket.corp.example/rest/api/latest", repository: "~alice/web",
		},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			detected, err := Detect(c.config)

			assert.NoError(t, err)
			assert.Equal(t, c.name, detected.Name())
			switch typed := detected.(type) {
			case *GitHub:
				assert.Equal(t, c.apiURL, typed.client.baseURL)
				assert.Equal(t, c.repository, typed.repository)
			case *GitLab:
				assert.Equal(t, c.apiURL, typed.client.baseURL)
				assert.Equal(t, NewGitLab("", c.repository, "").project, typed.project)
			case *AzureDevOps:
				assert.Equal(t, c.apiURL, typed.client.baseURL)
				assert.Equal(t, NewAzureDevOps("", c.repository, "").pullRequestsURI, typed.pullRequestsURI)
			case *Bitbucket:
				assert.Equal(t, c.apiURL, typed.client.baseURL)
				assert.Equal(t, NewBitbucket("", c.repository, "").pullRequestsURI, typed.pullRequestsURI)
			case *BitbucketServer:
				assert.Equal(t, c.apiURL, typed.client.baseURL)
				assert.Equal(t, c.repository, typed.project+"/"+typed.slug)
			}
		})
	}
}

func TestDetectErrors(t *testing.T) {
	_, err := Detect(Config{RemoteURL: "https://git.corp.example/org/web.git", Token: "t"})
	assert.ErrorIs(t, err, ErrUnknownProvider)
	assert.ErrorContains(t, err, "--scm-provider")

	_, err = Detect(Config{RemoteURL: "https://github.com/org/web.git"})
	assert.ErrorIs(t, err, ErrNoToken)

	_, err = Detect(Config{RemoteURL: "https://gitlab.com/org/web.git", Getenv: envOf(map[string]string{"CI_JOB_TOKEN": "j"})})
	assert.ErrorIs(t, err, ErrNoToken)
	assert.ErrorContains(t, err, "CI_JOB_TOKEN cannot open merge requests")

	_, err = Detect(Config{RemoteURL: "/srv/git/web.git", Provider: "github", Repository: "org/web", Token: "t"})
	assert.ErrorContains(t, err, "--scm-api-url")

	_, err = Detect(Config{RemoteURL: "https://github.com/org/web.git", Provider: "gitea", Token: "t"})
	assert.ErrorContains(t, err, "unsupported SCM provider")

	_, err = Detect(Config{RemoteURL: "https://bitbucket.org/team/web.git"})
	assert.ErrorIs(t, err, ErrNoToken)
	assert.ErrorContains(t, err, "BITBUCKET_TOKEN")

	_, err = Detect(Config{RemoteURL: "/agent/_work/1/s", Getenv: envOf(map[string]string{
		"TF_BUILD": "True", "BUILD_REPOSITORY_PROVIDER": "TfsGit", "SYSTEM_COLLECTIONURI": "https://dev.azure.com/org/",
		"SYSTEM_TEAMPROJECT": "project", "BUILD_REPOSITORY_NAME": "web",
	})})
	assert.ErrorIs(t, err, ErrNoToken)
	assert.ErrorContains(t, err, "SYSTEM_ACCESSTOKEN: $(System.AccessToken)")

	_, err = Detect(Config{RemoteURL: "/srv/git/web.git", Provider: "azure-devops", APIURL: "http://localhost:1", Repository: "org/project/web", Token: "t"})
	assert.ErrorContains(t, err, "Expected project/repository")

	_, err = Detect(Config{RemoteURL: "https://user:secret@git.corp.example/org/web.git", Token: "t"})
	assert.NotContains(t, err.Error(), "secret", "remote credentials never appear in errors")
}
