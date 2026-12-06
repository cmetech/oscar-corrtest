package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Step evidence bounds (PR1-009): each body is capped after redaction, and
// a run stores at most evidenceRunCap of bodies; later bodies keep only
// their size and content type, and the cut-off is recorded.
const (
	evidenceBodyCap = 64 << 10
	evidenceRunCap  = 64 << 20
	redacted        = "[REDACTED]"
)

// stepEvidence is a sanitized response body. Request headers and response
// headers are never captured.
type stepEvidence struct {
	ContentType string `json:"contentType"`
	Size        int    `json:"size"`
	Body        string `json:"body,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
	Withheld    string `json:"withheld,omitempty"`
}

// secretKeys are field names whose values are always redacted.
var secretKeys = []string{"password", "passwd", "secret", "token", "authorization", "api_key", "apikey", "x-api-key", "credential", "cookie", "private_key", "client_secret"}

func secretKey(k string, declared []string) bool {
	l := strings.ToLower(k)
	if slices.ContainsFunc(declared, func(d string) bool { return strings.EqualFold(d, k) }) {
		return true
	}
	return slices.ContainsFunc(secretKeys, func(s string) bool { return strings.Contains(l, s) })
}

var urlPattern = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s"'<>]+`)

// redactText strips URL queries and userinfo, then every stored credential
// value in raw, URL-encoded or base64 form (AC-5); used for strings and
// error text.
func (r *stepRun) redactText(s string) string {
	s = urlPattern.ReplaceAllStringFunc(s, func(m string) string {
		u, err := url.Parse(m)
		if err != nil {
			return redacted
		}
		if u.RawQuery != "" {
			u.RawQuery = "redacted"
		}
		if u.User != nil {
			u.User = url.User(redacted)
		}
		return u.String()
	})
	for _, v := range r.secrets() {
		for _, form := range []string{v, url.QueryEscape(v), url.PathEscape(v), base64.StdEncoding.EncodeToString([]byte(v)),
			base64.RawStdEncoding.EncodeToString([]byte(v)), base64.URLEncoding.EncodeToString([]byte(v)), base64.RawURLEncoding.EncodeToString([]byte(v))} {
			s = strings.ReplaceAll(s, form, redacted)
		}
	}
	return s
}

func (r *stepRun) secrets() []string {
	if r.e == nil || r.e.d.Steps == nil {
		return nil
	}
	var out []string
	for _, v := range r.e.d.Steps.Secrets() {
		if len(v) >= 4 { // a tiny value would redact ordinary text
			out = append(out, v)
		}
	}
	return out
}

// redactValue walks a decoded JSON value, redacting secret keys, declared
// secret outputs and secret text.
func (r *stepRun) redactValue(v any, declared []string) any {
	switch x := v.(type) {
	case map[string]any:
		for k, item := range x {
			if secretKey(k, declared) {
				x[k] = redacted
			} else {
				x[k] = r.redactValue(item, declared)
			}
		}
	case []any:
		for i, item := range x {
			x[i] = r.redactValue(item, declared)
		}
	case string:
		return r.redactText(x)
	}
	return v
}

// capture sanitizes a body before it is persisted or shown: redaction runs
// before the cap, and a body that cannot be parsed is stored as size and
// content type only (AC-5, AC-5a).
func (r *stepRun) capture(raw []byte, declared []string) stepEvidence {
	if len(raw) == 0 {
		return stepEvidence{ContentType: "none"}
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return r.withhold(len(raw), "body could not be parsed for redaction")
	}
	clean, _ := json.Marshal(r.redactValue(v, declared))
	r.mu.Lock()
	over := r.captured+min(len(clean), evidenceBodyCap) > evidenceRunCap
	firstCut := over && !r.cut
	if over {
		r.cut = true
	} else {
		r.captured += min(len(clean), evidenceBodyCap)
	}
	r.mu.Unlock()
	if over {
		if firstCut {
			r.cutoff()
		}
		return stepEvidence{ContentType: "application/json", Size: len(raw), Withheld: "run capture limit reached"}
	}
	ev := stepEvidence{ContentType: "application/json", Size: len(raw), Body: string(clean)}
	if len(ev.Body) > evidenceBodyCap {
		ev.Body, ev.Truncated = ev.Body[:evidenceBodyCap], true
	}
	return ev
}

func (r *stepRun) withhold(size int, why string) stepEvidence {
	return stepEvidence{ContentType: "unknown", Size: size, Withheld: why}
}

// cutoff records, once, that the run capture bound was reached.
func (r *stepRun) cutoff() {
	if r.e == nil || r.e.d.Store == nil {
		return
	}
	r.event(context.Background(), "campaign.evidence", "warn", "step evidence capture limit reached; later bodies keep size and content type only",
		map[string]int{"limit_bytes": evidenceRunCap})
}
