package source

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
)

// FileSource reads recommendations from a local JSON file in the same format as the
// remediation service's response. It stands in for the service in tests and demos.
type FileSource struct {
	Path string
}

func (s FileSource) GetRecommendations(ctx context.Context, request Request) ([]Recommendation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	content, err := os.ReadFile(s.Path)
	if err != nil {
		return nil, fmt.Errorf("%w. %s", ErrSourceUnavailable, err)
	}

	var response recommendationsResponse
	if err = json.Unmarshal(content, &response); err != nil {
		return nil, fmt.Errorf("%w. Malformed file %s. %s", ErrSourceUnavailable, s.Path, err)
	}

	return Filter(response.Recommendations, request), nil
}

// Filter keeps the recommendations that match the vulnerability and package filters of the
// request. An empty filter matches everything.
func Filter(recommendations []Recommendation, request Request) []Recommendation {
	vulnerabilities := toSet(request.Vulnerabilities)
	packages := toSet(request.Packages)

	filtered := []Recommendation{}
	for _, recommendation := range recommendations {
		if len(vulnerabilities) > 0 && !vulnerabilities[recommendation.VulnerabilityID] && !vulnerabilities[recommendation.CVE] {
			continue
		}
		if len(packages) > 0 && !packages[recommendation.Package] {
			continue
		}
		filtered = append(filtered, recommendation)
	}

	return filtered
}

func toSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[value] = true
	}

	return set
}
