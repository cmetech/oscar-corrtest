package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

type htmlAssertion struct {
	Kind, Explanation  string
	Verdict            domain.Verdict
	Expected, Observed int
}

type htmlCase struct {
	Name, Code, Verdict, Explanation string
	StartedAt, EndedAt               time.Time
	Assertions                       []htmlAssertion
}

func (c htmlCase) Duration() string { return Duration(c.StartedAt, c.EndedAt) }

// Duration formats a closed interval, or "unknown" when either end is missing.
func Duration(start, end time.Time) string {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return "unknown"
	}
	return end.Sub(start).Round(time.Second).String()
}

var htmlTemplate = template.Must(template.New("run").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>CorrTest run {{.Run.ID}}</title><style>
body{font:16px system-ui,sans-serif;line-height:1.5;max-width:70rem;margin:2rem auto;padding:0 1rem;color:#172033;background:#fff}
dl{display:grid;grid-template-columns:max-content 1fr;gap:.25rem 1rem}dt{font-weight:700}
table{border-collapse:collapse;width:100%}th,td{border:1px solid #c8cfdc;padding:.35rem .5rem;text-align:left;vertical-align:top}
@media(prefers-color-scheme:dark){body{color:#edf2ff;background:#111827}th,td{border-color:#374151}}
</style></head><body><h1>CorrTest run report</h1>
<dl><dt>Run</dt><dd>{{.Run.ID}}</dd><dt>Scenario</dt><dd>{{.Scenario}}</dd><dt>Status</dt><dd>{{.Run.Status}}</dd>
<dt>Verdict</dt><dd>{{.Run.Verdict}}</dd><dt>Cleanup</dt><dd>{{.Run.CleanupStatus}}</dd><dt>Duration</dt><dd>{{.Duration}}</dd>
<dt>Harness</dt><dd>{{.Run.HarnessVersion}}</dd>{{if .Run.TerminalError}}<dt>Error</dt><dd>{{.Run.TerminalError}}</dd>{{end}}</dl>
<h2>Cases</h2><table><thead><tr><th>Code</th><th>Case</th><th>Verdict</th><th>Duration</th><th>Assertions</th></tr></thead><tbody>
{{range .Cases}}<tr><td>{{.Code}}</td><td>{{.Name}}{{if .Explanation}}<br>{{.Explanation}}{{end}}</td><td>{{.Verdict}}</td><td>{{.Duration}}</td><td>
{{range .Assertions}}<div>{{.Kind}}: {{.Verdict}} (expected {{.Expected}}, observed {{.Observed}}){{if .Explanation}} - {{.Explanation}}{{end}}</div>{{end}}</td></tr>
{{else}}<tr><td colspan="5">No case results recorded.</td></tr>{{end}}</tbody></table></body></html>
`))

// HTML renders a self-contained, human-readable report from a run's stored canonical report.
func HTML(run domain.Run, scenario string) ([]byte, error) {
	var canonical struct {
		Pattern string     `json:"pattern"`
		Cases   []htmlCase `json:"cases"`
	}
	if len(run.CanonicalReportJSON) > 0 {
		if err := json.Unmarshal(run.CanonicalReportJSON, &canonical); err != nil {
			return nil, fmt.Errorf("decode canonical report: %w", err)
		}
	}
	if scenario == "" {
		scenario = canonical.Pattern
	}
	var start, end time.Time
	if run.StartedAt != nil {
		start = *run.StartedAt
	}
	if run.EndedAt != nil {
		end = *run.EndedAt
	}
	var out bytes.Buffer
	err := htmlTemplate.Execute(&out, map[string]any{"Run": run, "Scenario": scenario, "Cases": canonical.Cases, "Duration": Duration(start, end)})
	return out.Bytes(), err
}
