package oscar

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// UnknownVersion is recorded with every run: OSCAR 26.4's public middleware
// (/ext/mw, X-API-Key) has no endpoint that returns the product version.
const UnknownVersion = "unknown: OSCAR exposes no public middleware endpoint for its version"

// NotifierNames lists every configured notifier name from GET /api/v1/notifiers.
// A non-nil empty slice means the target has no notifiers.
func (c *Client) NotifierNames(ctx context.Context) ([]string, error) {
	values := url.Values{"perPage": {"100"}, "column": {"name"}, "order": {"asc"}}
	names := []string{}
	for page := 1; page <= maxListPages; page++ {
		values.Set("page", strconv.Itoa(page))
		var response struct {
			Total   int `json:"total_records"`
			Records []struct {
				Name string `json:"name"`
			} `json:"records"`
		}
		if err := c.doJSON(ctx, http.MethodGet, "/api/v1/notifiers", values, nil, &response); err != nil {
			return nil, err
		}
		for _, item := range response.Records {
			names = append(names, item.Name)
		}
		if listComplete(len(names), response.Total, len(response.Records), 100) {
			return names, nil
		}
	}
	return nil, paginationLimitError("GET /api/v1/notifiers")
}
