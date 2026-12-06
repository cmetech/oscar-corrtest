package oscar

import (
	"bytes"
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
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/compiler"
	"github.com/cmetech/oscar-corrtest/internal/domain"
)

const maxResponseBytes = 4 << 20
const maxListPages = 100

// maxLabelHistoryPages bounds HistoryByLabel (40,000 rows at perPage=100).
const maxLabelHistoryPages = 400

type Options struct {
	InputPath      string
	Now            func() time.Time
	Getenv         func(string) string
	HTTPClient     *http.Client
	HarnessVersion string
	PollInterval   time.Duration
}

type Client struct {
	ordinary            *ordinaryWebhookInput
	now                 func() time.Time
	profilePrecondition string
	baseURL             *url.URL
	targetID            string
	http                *http.Client
	credential          string
	harnessVersion      string
	pollInterval        time.Duration
}

func New(target domain.Target, options Options) (*Client, error) {
	if target.APIProfile != "public-v1" {
		return nil, fmt.Errorf("unsupported OSCAR API profile %q", target.APIProfile)
	}
	baseURL, err := url.Parse(target.BaseURL)
	if err != nil || baseURL.Host == "" {
		return nil, fmt.Errorf("invalid OSCAR base URL")
	}
	credential, err := ResolveCredential(target.Credential, options.Getenv)
	if err != nil {
		return nil, err
	}
	httpClient := options.HTTPClient
	if httpClient == nil {
		httpClient, err = httpClientFor(target.TLS, "target")
		if err != nil {
			return nil, err
		}
	}
	pollInterval := options.PollInterval
	if pollInterval <= 0 {
		pollInterval = time.Second
	}
	client := &Client{baseURL: baseURL, targetID: target.ID, http: httpClient, credential: credential, harnessVersion: options.HarnessVersion, pollInterval: pollInterval, now: options.Now}
	if client.now == nil {
		client.now = time.Now
	}
	if options.InputPath != "" && options.InputPath != "alert-engine" {
		if options.InputPath != "ordinary-webhook" {
			return nil, fmt.Errorf("unsupported input path %q", options.InputPath)
		}
		if err := client.configureOrdinary(target, options); err != nil {
			return nil, err
		}
	}
	return client, nil
}

// ResolveCredential reads an env, file or systemd credential reference without logging its value.
func ResolveCredential(reference domain.CredentialRef, getenv func(string) string) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	switch reference.Kind {
	case "":
		return strings.TrimSpace(getenv("OSCAR_API_KEY")), nil
	case domain.CredentialEnvironment:
		value := getenv(reference.Reference)
		if value == "" {
			return "", fmt.Errorf("credential environment reference %q is unavailable", reference.Reference)
		}
		return strings.TrimSpace(value), nil
	case domain.CredentialFile, domain.CredentialSystemd:
		path := reference.Reference
		if reference.Kind == domain.CredentialSystemd {
			directory := getenv("CREDENTIALS_DIRECTORY")
			if directory == "" {
				return "", fmt.Errorf("systemd credentials directory is unavailable")
			}
			path = directory + string(os.PathSeparator) + reference.Reference
		}
		value, err := os.ReadFile(path) // #nosec G304 -- path is the explicitly configured credential reference.
		if err != nil {
			return "", fmt.Errorf("resolve credential reference: %w", err)
		}
		return strings.TrimSpace(string(value)), nil
	default:
		return "", fmt.Errorf("unsupported credential reference kind %q", reference.Kind)
	}
}

func (c *Client) ValidateRule(ctx context.Context, rule compiler.RulePlan) error {
	var response struct {
		Valid  bool `json:"valid"`
		Errors []struct {
			Field   string `json:"field"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := c.doJSON(ctx, http.MethodPost, validateRulePath, nil, BuildRuleRequest(rule, c.harnessVersion), &response); err != nil {
		return err
	}
	if !response.Valid {
		return fmt.Errorf("OSCAR rejected correlation rule: %v", response.Errors)
	}
	return nil
}

func (c *Client) CreateRule(ctx context.Context, rule compiler.RulePlan) (Rule, error) {
	var wire ruleResponse
	if err := c.doJSON(ctx, http.MethodPost, createRulePath, nil, BuildRuleRequest(rule, c.harnessVersion), &wire); err != nil {
		return Rule{}, err
	}
	return wire.normalized(), nil
}

func (c *Client) GetRule(ctx context.Context, id int) (Rule, error) {
	var wire ruleResponse
	if err := c.doJSON(ctx, http.MethodGet, createRulePath+"/"+strconv.Itoa(id), nil, nil, &wire); err != nil {
		return Rule{}, err
	}
	return wire.normalized(), nil
}

// FindRules returns only exact-name matches after exhausting OSCAR's bounded quick-search pages.
func (c *Client) FindRules(ctx context.Context, name string) ([]Rule, error) {
	values := url.Values{"perPage": {"100"}, "column": {"id"}, "order": {"asc"}, "search": {name}}
	var result []Rule
	seen := 0
	for page := 1; page <= maxListPages; page++ {
		values.Set("page", strconv.Itoa(page))
		var response struct {
			Rows    []ruleResponse `json:"rows"`
			Total   int            `json:"total"`
			Page    int            `json:"page"`
			PerPage int            `json:"perPage"`
		}
		if err := c.doJSON(ctx, http.MethodGet, createRulePath, values, nil, &response); err != nil {
			return nil, err
		}
		seen += len(response.Rows)
		for _, item := range response.Rows {
			if item.Name == name {
				result = append(result, item.normalized())
			}
		}
		if listComplete(seen, response.Total, len(response.Rows), response.PerPage) {
			return result, nil
		}
	}
	return nil, paginationLimitError("GET /api/v1/correlation_rules")
}

func (c *Client) DeleteRule(ctx context.Context, id int) error {
	path := createRulePath + "/" + strconv.Itoa(id)
	err := c.doJSON(ctx, http.MethodDelete, path, nil, nil, nil)
	var machine *MachineError
	if errors.As(err, &machine) && machine.StatusCode == http.StatusConflict {
		// OSCAR deletes a rolling Threshold rule only once it is retired and
		// drained; retirement does not apply to other rules, which keep the 409.
		if c.doJSON(ctx, http.MethodPost, path+"/retire-rolling", nil, nil, nil) == nil {
			err = c.doJSON(ctx, http.MethodDelete, path, nil, nil, nil)
		}
	}
	if errors.As(err, &machine) && machine.StatusCode == http.StatusNotFound {
		return nil
	}
	return err
}

func (c *Client) Inject(ctx context.Context, alert compiler.AlertPlan) (InjectionResult, error) {
	if c.ordinary != nil {
		return InjectionResult{}, fmt.Errorf("ordinary webhook requires recorded injection")
	}
	payload, err := BuildAlertRequest(alert)
	if err != nil {
		return InjectionResult{}, err
	}
	return c.sendAlert(ctx, payload)
}

// ResolveHistory emits one cleanup-only resolved alert using the authoritative
// OSCAR history fingerprint. User-authored plans cannot access this override.
func (c *Client) ResolveHistory(ctx context.Context, record HistoryRecord) (InjectionResult, error) {
	if c.ordinary != nil && record.Labels["oscar_test_alert_class"] != "synthetic" {
		return InjectionResult{}, fmt.Errorf("ordinary source cleanup requires retained episode and recorded receiver request")
	}
	payload, err := BuildResolutionRequest(record)
	if err != nil {
		return InjectionResult{}, err
	}
	return c.sendAlert(ctx, payload)
}

func (c *Client) sendAlert(ctx context.Context, payload AlertGroupRequest) (InjectionResult, error) {
	status, raw, err := c.do(ctx, http.MethodPost, alertsPath, nil, payload)
	if err != nil {
		return InjectionResult{}, err
	}
	return classifyInjection(status, raw), nil
}

func classifyInjection(status int, raw []byte) InjectionResult {
	result := InjectionResult{StatusCode: status, Body: raw, Class: InjectionIndeterminate}
	var response struct {
		Status   string `json:"status"`
		Message  string `json:"message"`
		Details  string `json:"details"`
		TaskID   string `json:"task_id"`
		ID       string `json:"id"`
		Accepted *int   `json:"accepted"`
		Rejected *int   `json:"rejected"`
		Queued   *bool  `json:"queued"`
	}
	if json.Unmarshal(raw, &response) == nil {
		result.TaskID = response.TaskID
		if result.TaskID == "" {
			result.TaskID = response.ID
		}
		switch strings.ToLower(response.Status) {
		case "accepted", "scheduled", "success", "ok":
			result.Class = InjectionAccepted
		case "acl_filtered", "filtered", "rate_limited", "rejected", "dropped":
			result.Class = InjectionRejected
		case "queued", "circuit_breaker_queued":
			result.Class = InjectionQueued
		case "partial", "partially_accepted":
			result.Class = InjectionPartial
		}
		if response.ID != "" && strings.EqualFold(response.Status, "Alert group processing initiated in async mode") {
			result.Class = InjectionAccepted
		}
		if response.Accepted != nil && response.Rejected != nil && *response.Rejected > 0 {
			result.Class = InjectionPartial
		}
		if response.Queued != nil && *response.Queued {
			result.Class = InjectionQueued
		}
		text := strings.ToLower(strings.Join([]string{response.Status, response.Message, response.Details}, " "))
		switch {
		case strings.Contains(text, "alert rate limited"), strings.Contains(text, "acl filtered"), strings.Contains(text, "filtered by acl"), strings.Contains(text, "dropped"):
			result.Class = InjectionRejected
		case strings.Contains(text, "rate_limited") && (strings.Contains(text, "accepted") || strings.Contains(text, "processing may be delayed")):
			result.Class = InjectionQueued
		}
	}
	return result
}

func (c *Client) FindHistory(ctx context.Context, query HistoryQuery) ([]HistoryRecord, error) {
	values := historyQueryValues(query.AlertName, formattedTime(query.Start), formattedTime(query.End))
	var result []HistoryRecord
	seen := 0
	for page := 1; page <= maxListPages; page++ {
		values.Set("page", strconv.Itoa(page))
		var response historyListResponse
		if err := c.doJSON(ctx, http.MethodGet, historyPath, values, nil, &response); err != nil {
			return nil, err
		}
		seen += len(response.Records)
		for _, record := range response.Records {
			if record.AlertName != query.AlertName {
				continue
			}
			result = append(result, record.normalized())
		}
		if listComplete(seen, response.TotalRecords, len(response.Records), response.PerPage) || (response.TotalPages > 0 && page >= response.TotalPages) {
			return result, nil
		}
	}
	return nil, paginationLimitError("GET /api/v1/alerts/history")
}

// HistoryByLabel lists History rows whose label key equals value in [start, end].
func (c *Client) HistoryByLabel(ctx context.Context, key, value string, start, end time.Time) ([]HistoryRecord, error) {
	filter, _ := json.Marshal(map[string]any{"items": []any{map[string]any{"field": "label:" + key, "operator": "equals", "value": value}}, "logicOperator": "and"})
	values := url.Values{
		"perPage": {"100"}, "order": {"asc"}, "column": {"createdAt"},
		"start_datetime": {formattedTime(start)}, "end_datetime": {formattedTime(end)}, "filter": {string(filter)},
	}
	var result []HistoryRecord
	seen := 0
	for page := 1; page <= maxLabelHistoryPages; page++ {
		values.Set("page", strconv.Itoa(page))
		var response historyListResponse
		if err := c.doJSON(ctx, http.MethodGet, historyPath, values, nil, &response); err != nil {
			return nil, err
		}
		seen += len(response.Records)
		for _, record := range response.Records {
			result = append(result, record.normalized())
		}
		if listComplete(seen, response.TotalRecords, len(response.Records), response.PerPage) || (response.TotalPages > 0 && page >= response.TotalPages) {
			return result, nil
		}
	}
	return nil, paginationLimitError("GET /api/v1/alerts/history")
}

func (c *Client) CorrelationAudit(ctx context.Context, fingerprint string) ([]AuditRecord, error) {
	values := correlationAuditQueryValues(fingerprint)
	var result []AuditRecord
	seen := 0
	for page := 1; page <= maxListPages; page++ {
		values.Set("page", strconv.Itoa(page))
		var response auditListResponse
		if err := c.doJSON(ctx, http.MethodGet, correlationAuditPath, values, nil, &response); err != nil {
			return nil, err
		}
		seen += len(response.Rows)
		for _, record := range response.Rows {
			result = append(result, record.normalized())
		}
		if listComplete(seen, response.Total, len(response.Rows), response.PerPage) {
			return result, nil
		}
	}
	return nil, paginationLimitError("GET /api/v1/correlation_rules/audit")
}

func (c *Client) NotificationAudit(ctx context.Context, fingerprint string, start, end time.Time) ([]NotificationRecord, error) {
	values := notificationAuditQueryValues(fingerprint, formattedTime(start), formattedTime(end))
	var result []NotificationRecord
	seen := 0
	for page := 1; page <= maxListPages; page++ {
		values.Set("page", strconv.Itoa(page))
		var response struct {
			Items   []notificationWire `json:"items"`
			Rows    []notificationWire `json:"rows"`
			Records []notificationWire `json:"records"`
			Total   int                `json:"total"`
			PerPage int                `json:"per_page"`
		}
		if err := c.doJSON(ctx, http.MethodGet, notificationAuditPath, values, nil, &response); err != nil {
			return nil, err
		}
		wires := response.Items
		if len(wires) == 0 {
			wires = response.Rows
		}
		if len(wires) == 0 {
			wires = response.Records
		}
		seen += len(wires)
		for _, wire := range wires {
			if wire.AlertFingerprint == fingerprint {
				result = append(result, NotificationRecord{ID: wire.ID, AlertFingerprint: wire.AlertFingerprint, NotifierType: wire.NotifierType, Status: wire.Status, CreatedAt: wire.CreatedAt.Time, Labels: wire.Labels})
			}
		}
		if listComplete(seen, response.Total, len(wires), response.PerPage) {
			return result, nil
		}
	}
	return nil, paginationLimitError("GET /api/v1/notification-audit/")
}

func listComplete(seen, total, pageRows, declaredPerPage int) bool {
	if total > 0 {
		return seen >= total
	}
	pageSize := declaredPerPage
	if pageSize <= 0 {
		pageSize = 100
	}
	return pageRows < pageSize
}

func paginationLimitError(operation string) error {
	return &MachineError{Operation: operation, Code: "pagination_limit", Detail: "OSCAR list exceeded the 100-page safety bound"}
}

// ProbeLabelSurvival injects one diagnostic alert and reads its server identity
// back from history. It creates no rule and never trusts the transport fingerprint.
func (c *Client) ProbeLabelSurvival(ctx context.Context, runID, shortToken string) (LabelProbeResult, error) {
	alert, err := BuildLabelProbeAlert(runID, shortToken)
	if err != nil {
		return LabelProbeResult{}, err
	}
	name, labels := alert.Name, alert.Labels
	result, err := c.Inject(ctx, alert)
	if err != nil {
		return LabelProbeResult{}, err
	}
	probe := LabelProbeResult{Accepted: result.Class == InjectionAccepted}
	if !probe.Accepted {
		return probe, nil
	}
	start := time.Now().UTC().Add(-5 * time.Second)
	for {
		records, findErr := c.FindHistory(ctx, HistoryQuery{AlertName: name, Start: start, End: time.Now().UTC().Add(time.Minute)})
		if findErr != nil {
			return probe, findErr
		}
		if len(records) == 1 {
			probe.HistoryFound, probe.Fingerprint, probe.Labels = true, records[0].Fingerprint, records[0].Labels
			for key, value := range labels {
				if key == "severity" {
					continue
				}
				if records[0].Labels[key] != value {
					probe.MissingLabels = append(probe.MissingLabels, key)
				}
			}
			sort.Strings(probe.MissingLabels)
			// Resolve the diagnostic occurrence so every run leaves nothing firing.
			// A failed cleanup is flagged, not fatal: compatibility is about labels.
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			clear, clearErr := c.ResolveHistory(cleanupCtx, records[0])
			probe.CleanupForwarded = clearErr == nil && clear.Class == InjectionAccepted
			probe.CleanupRequired = !probe.CleanupForwarded
			return probe, nil
		}
		if len(records) > 1 {
			return probe, fmt.Errorf("label probe history identity was not unique")
		}
		select {
		case <-ctx.Done():
			return probe, ctx.Err()
		case <-time.After(c.pollInterval):
		}
	}
}

func (c *Client) doJSON(ctx context.Context, method, path string, query url.Values, input, output any) error {
	_, raw, err := c.do(ctx, method, path, query, input)
	if err != nil {
		return err
	}
	if output == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(output); err != nil {
		return &MachineError{Operation: method + " " + path, Code: "invalid_json", Detail: "OSCAR returned malformed JSON"}
	}
	return nil
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, input any) (int, []byte, error) {
	endpoint := *c.baseURL
	endpoint.Path = strings.TrimRight(c.baseURL.Path, "/") + path
	endpoint.RawQuery = query.Encode()
	var encoded []byte
	if input != nil {
		var err error
		encoded, err = json.Marshal(input)
		if err != nil {
			return 0, nil, fmt.Errorf("encode OSCAR request: %w", err)
		}
	}
	return c.doBytes(ctx, method, path, &endpoint, encoded, c.http)
}

func (c *Client) doBytes(ctx context.Context, method, path string, endpoint *url.URL, encoded []byte, transport *http.Client) (int, []byte, error) {
	status, body, _, err := c.doBytesWithHeaders(ctx, method, path, endpoint, encoded, transport)
	return status, body, err
}

func (c *Client) doBytesWithHeaders(ctx context.Context, method, path string, endpoint *url.URL, encoded []byte, transport *http.Client) (int, []byte, http.Header, error) {
	return c.doPreparedBytesWithHeaders(ctx, method, path, endpoint, encoded, transport, nil)
}

type preparedRequestHeaders struct {
	host, userAgent string
}

func (c *Client) doPreparedBytesWithHeaders(ctx context.Context, method, path string, endpoint *url.URL, encoded []byte, transport *http.Client, prepared *preparedRequestHeaders) (int, []byte, http.Header, error) {
	var body io.Reader
	if encoded != nil {
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("build OSCAR request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	if c.profilePrecondition != "" {
		request.Header.Set("If-Match", c.profilePrecondition)
	}
	request.Header.Set("User-Agent", "oscar-corrtest/"+c.harnessVersion)
	if encoded != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if c.credential != "" {
		request.Header.Set("X-API-Key", c.credential)
	}
	if prepared != nil {
		request.Host = prepared.host
		request.Header.Set("User-Agent", prepared.userAgent)
		// Prepared non-idempotent POST bodies must not be replayed by the transport.
		request.GetBody = nil
	}
	response, err := transport.Do(request)
	if err != nil {
		return 0, nil, nil, &MachineError{Operation: method + " " + path, Code: "transport", Detail: "OSCAR request failed"}
	}
	defer response.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if readErr != nil {
		return response.StatusCode, nil, response.Header, &MachineError{Operation: method + " " + path, Code: "read", Detail: "could not read OSCAR response"}
	}
	if len(raw) > maxResponseBytes {
		return response.StatusCode, nil, response.Header, &MachineError{Operation: method + " " + path, Code: "response_too_large", Detail: "OSCAR response exceeded 4 MiB"}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return response.StatusCode, nil, response.Header, &MachineError{Operation: method + " " + path, StatusCode: response.StatusCode, Code: "http_error", Detail: safeDetail(raw)}
	}
	return response.StatusCode, raw, response.Header, nil
}

func safeDetail(raw []byte) string {
	var value struct {
		Detail json.RawMessage `json:"detail"`
	}
	if json.Unmarshal(raw, &value) != nil {
		return http.StatusText(http.StatusBadGateway)
	}
	var detail string
	var coded struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(value.Detail, &coded) == nil && coded.Code != "" {
		detail = coded.Code // {"detail":{"code":...}} (fingerprint policies); other keys are not echoed
	} else if json.Unmarshal(value.Detail, &detail) != nil {
		// FastAPI validation errors: [{"loc": [...], "msg": "..."}]. Never echo "input".
		var items []struct {
			Loc []any  `json:"loc"`
			Msg string `json:"msg"`
		}
		_ = json.Unmarshal(value.Detail, &items)
		parts := make([]string, 0, len(items))
		for _, item := range items {
			loc := make([]string, len(item.Loc))
			for i, part := range item.Loc {
				loc[i] = fmt.Sprint(part)
			}
			parts = append(parts, strings.Join(loc, ".")+": "+item.Msg)
		}
		detail = strings.Join(parts, "; ")
	}
	if detail == "" {
		return http.StatusText(http.StatusBadGateway)
	}
	if len(detail) > 512 {
		return detail[:512]
	}
	return detail
}

type ruleResponse struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Pattern     string `json:"pattern"`
	Description string `json:"description"`
}

func (r ruleResponse) normalized() Rule {
	return Rule{ID: r.ID, Name: r.Name, Pattern: r.Pattern, Description: r.Description}
}

type labelWire struct {
	Label string `json:"Label"`
	Value string `json:"Value"`
}

type annotationWire struct {
	Annotation string `json:"Annotation"`
	Value      string `json:"Value"`
}

type historyWire struct {
	Acknowledged      bool             `json:"acknowledged"`
	SourceSeverity    string           `json:"source_severity"`
	EffectiveSeverity string           `json:"effective_severity"`
	TicketID          string           `json:"ticket_id"`
	OccurrenceCount   int              `json:"occurrence_count"`
	EpisodeNumber     int              `json:"episode_number"`
	OriginalSeverity  *string          `json:"original_severity"`
	Severity          *string          `json:"severity"`
	StartsAt          flexTime         `json:"startsAt"`
	ID                any              `json:"id"`
	AlertName         string           `json:"alertname"`
	Fingerprint       string           `json:"fingerprint"`
	Status            string           `json:"status"`
	CreatedAt         flexTime         `json:"createdAt"`
	Labels            []labelWire      `json:"labels"`
	Annotations       []annotationWire `json:"annotations"`
}

func (r historyWire) normalized() HistoryRecord {
	result := HistoryRecord{Acknowledged: r.Acknowledged, SourceSeverity: r.SourceSeverity, EffectiveSeverity: r.EffectiveSeverity, TicketID: r.TicketID, OccurrenceCount: r.OccurrenceCount, EpisodeNumber: r.EpisodeNumber, OriginalSeverity: r.OriginalSeverity, Severity: r.Severity, StartsAt: r.StartsAt.Time, ID: fmt.Sprint(r.ID), AlertName: r.AlertName, Fingerprint: r.Fingerprint, Status: r.Status, CreatedAt: r.CreatedAt.Time, Labels: map[string]string{}, Annotations: map[string]string{}}
	for _, item := range r.Labels {
		result.Labels[item.Label] = item.Value
	}
	for _, item := range r.Annotations {
		result.Annotations[item.Annotation] = item.Value
	}
	// OSCAR returns alertname as a top-level field rather than inside the label
	// array; fold it back so the identity contract sees a complete label set.
	if r.AlertName != "" {
		if _, ok := result.Labels["alertname"]; !ok {
			result.Labels["alertname"] = r.AlertName
		}
	}
	return result
}

type historyListResponse struct {
	TotalRecords int           `json:"total_records"`
	TotalPages   int           `json:"total_pages"`
	Page         int           `json:"page"`
	PerPage      int           `json:"per_page"`
	Records      []historyWire `json:"records"`
}

type auditWire struct {
	RuleIdentityNull    bool              `json:"-"`
	ID                  int               `json:"id"`
	CreatedAt           flexTime          `json:"created_at"`
	AlertFingerprint    string            `json:"alert_fingerprint"`
	RuleID              int               `json:"rule_id"`
	RuleName            string            `json:"rule_name"`
	Pattern             string            `json:"pattern"`
	Outcome             string            `json:"outcome"`
	SuppressedNotifiers []string          `json:"suppressed_notifiers"`
	ParentFingerprint   string            `json:"parent_fingerprint"`
	AddedLabels         map[string]string `json:"added_labels"`
	Reason              string            `json:"reason"`
}

// Missing keys and zero-valued identities are not equivalent to explicit nulls.
func (r *auditWire) UnmarshalJSON(raw []byte) error {
	type plain auditWire
	var decoded plain
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	var identity map[string]json.RawMessage
	if err := json.Unmarshal(raw, &identity); err != nil {
		return err
	}
	decoded.RuleIdentityNull = true
	for _, key := range []string{"rule_id", "rule_name", "pattern"} {
		if string(bytes.TrimSpace(identity[key])) != "null" {
			decoded.RuleIdentityNull = false
		}
	}
	*r = auditWire(decoded)
	return nil
}

func (r auditWire) normalized() AuditRecord {
	return AuditRecord{RuleIdentityNull: r.RuleIdentityNull, ID: r.ID, CreatedAt: r.CreatedAt.Time, AlertFingerprint: r.AlertFingerprint, RuleID: r.RuleID, RuleName: r.RuleName,
		Pattern: r.Pattern, Outcome: r.Outcome, SuppressedNotifiers: r.SuppressedNotifiers, ParentFingerprint: r.ParentFingerprint, AddedLabels: r.AddedLabels, Reason: r.Reason}
}

type auditListResponse struct {
	Rows    []auditWire `json:"rows"`
	Total   int         `json:"total"`
	Page    int         `json:"page"`
	PerPage int         `json:"perPage"`
}

type notificationWire struct {
	ID               string            `json:"id"`
	AlertFingerprint string            `json:"alert_fingerprint"`
	NotifierType     string            `json:"notifier_type"`
	Status           string            `json:"status"`
	CreatedAt        flexTime          `json:"created_at"`
	Labels           map[string]string `json:"labels"`
}

// DoJSON is the exported form of doJSON so sibling packages reuse TLS, credentials and response caps.
func (c *Client) DoJSON(ctx context.Context, method, path string, query url.Values, in, out any) error {
	return c.doJSON(ctx, method, path, query, in, out)
}

// httpClientFor builds a TLS 1.2+ client honouring an explicit insecure flag or
// custom CA. label names the endpoint in errors ("target", "ticket backend").
func httpClientFor(policy domain.TLSPolicy, label string) (*http.Client, error) {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: policy.Insecure} // #nosec G402 -- verification stays on unless the operator explicitly opts out per endpoint.
	if policy.CAPath != "" {
		pem, err := os.ReadFile(policy.CAPath) // #nosec G304 -- operator-selected absolute CA path is the endpoint contract.
		if err != nil {
			return nil, fmt.Errorf("read %s CA: %w", label, err)
		}
		pool, poolErr := x509.SystemCertPool()
		if poolErr != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s CA file contains no certificates", label)
		}
		tlsConfig.RootCAs = pool
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = tlsConfig
	return &http.Client{Transport: transport, Timeout: 30 * time.Second}, nil
}

// DoRaw sends one JSON request and returns the status and body (CorrTest
// api-call steps). Status 0 means the outcome is unknown.
func (c *Client) DoRaw(ctx context.Context, method, path string, input any) (int, []byte, error) {
	return c.do(ctx, method, path, nil, input)
}
