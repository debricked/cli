package source

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/debricked/cli/internal/client"
)

// RecommendationsUri is the proposed endpoint of the remediation service. It is provisional
// until the service's contract is agreed.
const RecommendationsUri = "/api/1.0/open/remediation/recommendations"

const maxErrorBodyLength = 300

type recommendationsResponse struct {
	Recommendations []Recommendation `json:"recommendations"`
}

// HTTPSource gets recommendations from the remediation service through the Debricked API client,
// which handles authentication and retries.
type HTTPSource struct {
	DebClient client.IDebClient
}

func (s HTTPSource) GetRecommendations(ctx context.Context, request Request) ([]Recommendation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	body, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}

	res, err := s.DebClient.Post(RecommendationsUri, "application/json", bytes.NewBuffer(body), 0)
	if err != nil {
		return nil, fmt.Errorf("%w. %s", ErrSourceUnavailable, err)
	}
	defer func() { _ = res.Body.Close() }()

	content, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, fmt.Errorf("%w. %s", ErrSourceUnavailable, err)
	}

	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf(
			"%w. Status code: %d. %s",
			ErrSourceUnavailable,
			res.StatusCode,
			truncate(string(content), maxErrorBodyLength),
		)
	}

	var response recommendationsResponse
	if err = json.Unmarshal(content, &response); err != nil {
		return nil, fmt.Errorf("%w. Malformed response. %s", ErrSourceUnavailable, err)
	}

	// The service is expected to filter, but filtering again keeps the CLI's behaviour
	// independent of it.
	return Filter(response.Recommendations, request), nil
}

func truncate(value string, length int) string {
	if len(value) <= length {
		return value
	}

	return value[:length] + "…"
}
