package oscar

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

// ElasticCases is a read-only Kibana Cases client. OSCAR's ElasticHandler
// creates each ticket as a case and returns the case id as the ticket id.
// Every request is a GET; there is no write path.
type ElasticCases struct {
	baseURL      *url.URL
	http         *http.Client
	credential   string
	userAgent    string
	pollInterval time.Duration
}

// CaseLookup selects a case by OSCAR ticket id (the Kibana case id) or by an
// alert fingerprint found in the case title or description.
type CaseLookup struct {
	TicketID    string `json:"ticketId,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

type TicketComment struct {
	ID        string `json:"id"`
	Comment   string `json:"comment"`
	CreatedAt string `json:"createdAt"`
	CreatedBy string `json:"createdBy,omitempty"`
}

type TicketCase struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Status      string          `json:"status"`
	Severity    string          `json:"severity"`
	Tags        []string        `json:"tags,omitempty"`
	CreatedAt   string          `json:"createdAt"`
	UpdatedAt   string          `json:"updatedAt"`
	Comments    []TicketComment `json:"comments"`
}

// CaseNotFoundError reports that no case matched before the wait ran out.
type CaseNotFoundError struct {
	LastQuery string `json:"lastQuery"`
}

func (e *CaseNotFoundError) Error() string { return "case not found; last query: " + e.LastQuery }

func NewElasticCases(binding domain.TicketBackendBinding, options Options) (*ElasticCases, error) {
	if err := binding.Validate(); err != nil {
		return nil, err
	}
	baseURL, _ := url.Parse(binding.URL)
	credential, err := resolveCredential(binding.Credential, options.Getenv)
	if err != nil {
		return nil, err
	}
	httpClient := options.HTTPClient
	if httpClient == nil {
		tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: binding.TLS.Insecure} // #nosec G402 -- explicit per-backend operator choice.
		if binding.TLS.CAPath != "" {
			pem, readErr := os.ReadFile(binding.TLS.CAPath) // #nosec G304 -- operator-selected absolute CA path.
			if readErr != nil {
				return nil, fmt.Errorf("read ticket backend CA: %w", readErr)
			}
			pool, poolErr := x509.SystemCertPool()
			if poolErr != nil {
				pool = x509.NewCertPool()
			}
			if !pool.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("ticket backend CA file contains no certificates")
			}
			tlsConfig.RootCAs = pool
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = tlsConfig
		httpClient = &http.Client{Transport: transport, Timeout: 30 * time.Second}
	}
	pollInterval := options.PollInterval
	if pollInterval <= 0 {
		pollInterval = 2 * time.Second
	}
	return &ElasticCases{baseURL: baseURL, http: httpClient, credential: credential, userAgent: "oscar-corrtest/" + options.HarnessVersion, pollInterval: pollInterval}, nil
}

// CheckAccess proves the Cases API is reachable and the key can read cases.
func (c *ElasticCases) CheckAccess(ctx context.Context) error {
	return c.get(ctx, "/api/cases/_find", url.Values{"perPage": {"1"}}, &struct{}{})
}

// FindCase polls until the case exists or wait elapses. Auth and server errors
// stop immediately; a missing case keeps polling.
func (c *ElasticCases) FindCase(ctx context.Context, lookup CaseLookup, wait time.Duration) (TicketCase, error) {
	if (lookup.TicketID == "") == (lookup.Fingerprint == "") {
		return TicketCase{}, fmt.Errorf("case lookup needs exactly one of ticket ID or fingerprint")
	}
	deadline := time.Now().Add(wait)
	for {
		found, lastQuery, err := c.lookupOnce(ctx, lookup)
		if err != nil || found != nil {
			if found != nil {
				return *found, nil
			}
			return TicketCase{}, err
		}
		if !time.Now().Before(deadline) {
			return TicketCase{}, &CaseNotFoundError{LastQuery: lastQuery}
		}
		select {
		case <-ctx.Done():
			return TicketCase{}, ctx.Err()
		case <-time.After(c.pollInterval):
		}
	}
}

func (c *ElasticCases) lookupOnce(ctx context.Context, lookup CaseLookup) (*TicketCase, string, error) {
	id := lookup.TicketID
	if id == "" {
		query := url.Values{"search": {lookup.Fingerprint}, "searchFields": {"title", "description"}, "sortField": {"createdAt"}, "sortOrder": {"desc"}, "perPage": {"1"}}
		lastQuery := "GET /api/cases/_find?" + query.Encode()
		var page struct {
			Cases []struct {
				ID string `json:"id"`
			} `json:"cases"`
		}
		if err := c.get(ctx, "/api/cases/_find", query, &page); err != nil {
			return nil, lastQuery, err
		}
		if len(page.Cases) == 0 {
			return nil, lastQuery, nil
		}
		id = page.Cases[0].ID
	}
	path := "/api/cases/" + url.PathEscape(id)
	var raw struct {
		ID          string   `json:"id"`
		Title       string   `json:"title"`
		Description string   `json:"description"`
		Status      string   `json:"status"`
		Severity    string   `json:"severity"`
		Tags        []string `json:"tags"`
		CreatedAt   string   `json:"created_at"`
		UpdatedAt   string   `json:"updated_at"`
	}
	if err := c.get(ctx, path, nil, &raw); err != nil {
		var machine *MachineError
		if errors.As(err, &machine) && machine.StatusCode == http.StatusNotFound {
			return nil, "GET " + path, nil
		}
		return nil, "GET " + path, err
	}
	var comments struct {
		Comments []struct {
			ID        string `json:"id"`
			Comment   string `json:"comment"`
			CreatedAt string `json:"created_at"`
			CreatedBy struct {
				Username string `json:"username"`
			} `json:"created_by"`
		} `json:"comments"`
	}
	// shortcut: first 100 comments only; page if a case ever carries more.
	if err := c.get(ctx, path+"/comments/_find", url.Values{"perPage": {"100"}}, &comments); err != nil {
		return nil, "GET " + path, err
	}
	found := TicketCase{ID: raw.ID, Title: raw.Title, Description: raw.Description, Status: raw.Status, Severity: raw.Severity, Tags: raw.Tags, CreatedAt: raw.CreatedAt, UpdatedAt: raw.UpdatedAt, Comments: []TicketComment{}}
	for _, item := range comments.Comments {
		found.Comments = append(found.Comments, TicketComment{ID: item.ID, Comment: item.Comment, CreatedAt: item.CreatedAt, CreatedBy: item.CreatedBy.Username})
	}
	return &found, "GET " + path, nil
}

// get is the only request path: GET with ApiKey auth. Errors never echo the
// response body or the key.
func (c *ElasticCases) get(ctx context.Context, path string, query url.Values, output any) error {
	endpoint := *c.baseURL
	endpoint.Path = strings.TrimRight(c.baseURL.Path, "/") + path
	endpoint.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "ApiKey "+c.credential)
	request.Header.Set("kbn-xsrf", "true")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", c.userAgent)
	response, err := c.http.Do(request)
	if err != nil {
		return &MachineError{Operation: "GET " + path, Code: "unreachable", Detail: "Kibana Cases API is unreachable: " + err.Error()}
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("read Kibana response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return &MachineError{Operation: "GET " + path, StatusCode: response.StatusCode, Code: "http_error", Detail: http.StatusText(response.StatusCode)}
	}
	if err := json.Unmarshal(raw, output); err != nil {
		return fmt.Errorf("decode Kibana response for GET %s: %w", path, err)
	}
	return nil
}
