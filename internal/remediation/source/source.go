// Package source provides the remediation recommendations that `debricked remediate` applies.
//
// The recommendations will come from a separate remediation service whose contract is not final.
// Everything else in the CLI depends only on IRecommendationSource, so the contract can change
// without touching the rest of the remediation flow.
package source

import (
	"context"
	"errors"
)

var ErrSourceUnavailable = errors.New("remediation recommendations are unavailable")

// Recommendation is one dependency update that fixes one vulnerability.
type Recommendation struct {
	VulnerabilityID string `json:"vulnerabilityId"`
	CVE             string `json:"cve,omitempty"`
	Severity        string `json:"severity,omitempty"`
	// Ecosystem is the package ecosystem, e.g. npm, golang, maven, pypi, composer or nuget.
	Ecosystem      string `json:"ecosystem"`
	Package        string `json:"package"`
	CurrentVersion string `json:"currentVersion"`
	FixedVersion   string `json:"fixedVersion"`
	// Direct is true when the package is declared in a manifest, false when it is transitive.
	Direct bool `json:"direct"`
	// ManifestHints are repository-relative manifest paths the package was found in, if known.
	ManifestHints []string `json:"manifestHints,omitempty"`
}

// Request identifies the scanned commit to get recommendations for.
type Request struct {
	Repository      string   `json:"repository"`
	Commit          string   `json:"commit"`
	Vulnerabilities []string `json:"vulnerabilities,omitempty"`
	Packages        []string `json:"packages,omitempty"`
}

type IRecommendationSource interface {
	GetRecommendations(ctx context.Context, request Request) ([]Recommendation, error)
}
