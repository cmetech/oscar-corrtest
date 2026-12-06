package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/campaign/targetops"
	"github.com/cmetech/oscar-corrtest/internal/compiler"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/oscar"
	"github.com/cmetech/oscar-corrtest/internal/runtime"
)

// StepOps is the target surface the step executor needs beyond Target
// (OSC-492): correlation rules, raw API calls, Kibana cases and the
// notification audit. The real implementation binds *oscar.Client and
// *oscar.ElasticCases.
type StepOps interface {
	CreateRule(ctx context.Context, rule compiler.RulePlan) (string, error)
	FindRules(ctx context.Context, name string) ([]string, error)
	DeleteRule(ctx context.Context, id string) error
	// Call sends one request; status 0 means the outcome is unknown.
	Call(ctx context.Context, method, path string, body any) (status int, resp []byte, err error)
	// FindCase returns the Kibana case of an OSCAR ticket id; found is false
	// while it does not exist. A nil ticket backend returns an error.
	FindCase(ctx context.Context, ticketID string) (c oscar.TicketCase, found bool, err error)
	Notifications(ctx context.Context, fingerprint string, start, end time.Time) (int, error)
	// Secrets are the stored credential values evidence must never show.
	Secrets() []string
}

// Step journal kinds: each is recorded before its request is sent (AC-3).
const (
	kindStepRule    = "step_rule"    // ObjectID: owned rule name
	kindStepPolicy  = "step_policy"  // Prior: policyPrior keyed by owned name
	kindStepAlert   = "step_alert"   // ObjectID: alertname of a run-labelled firing
	kindStepCall    = "step_call"    // Prior: stepCallPrior
	kindStepSetting = "step_setting" // Prior: stepCallPrior with the saved value
)

const (
	stepPoll           = 2 * time.Second
	stepDefaultTimeout = time.Minute
	stepEvent          = "campaign.step"
)

// stepCallPrior is what an api-call journal entry needs to undo itself.
type stepCallPrior struct {
	Cleanup scenario.Request `json:"cleanup"`
	// Prior is a global setting's saved value, put back when Cleanup has no
	// body, and re-read through PriorRead to verify the restore.
	Prior     json.RawMessage   `json:"prior,omitempty"`
	PriorRead *scenario.Request `json:"priorRead,omitempty"`
}

// stepResult is one step's outcome, persisted (sanitized) as evidence.
type stepResult struct {
	Section  string        `json:"section"`
	Name     string        `json:"name"`
	Type     string        `json:"type"`
	Status   string        `json:"status"` // passed | failed | skipped
	Detail   string        `json:"detail,omitempty"`
	Gap      string        `json:"gap,omitempty"`
	Evidence *stepEvidence `json:"evidence,omitempty"`
	At       time.Time     `json:"at"`
}

// stepRun executes one scenario's steps.
type stepRun struct {
	e      *Engine
	id     string
	plan   scenario.StepPlan
	prefix string
	labels map[string]string
	start  time.Time

	mu       sync.Mutex
	events   map[string]time.Time
	results  []stepResult
	captured int  // evidence bytes stored this run
	cut      bool // the run capture bound was reached
}

func newStepRun(e *Engine, id string, o runtime.CampaignOptions) *stepRun {
	prefix := o.NamePrefix
	if prefix == "" { // an exclusive run still owns its objects by prefix
		prefix = "ct-" + strings.TrimPrefix(id, "camp_") + "-"
	}
	labels := map[string]string{"campaign_run": id}
	for k, v := range o.Labels {
		labels[k] = v
	}
	plan := scenario.StepPlan{}
	if o.Scenario.Steps != nil {
		plan = *o.Scenario.Steps
	}
	return &stepRun{e: e, id: id, plan: plan, prefix: prefix, labels: labels, events: map[string]time.Time{}}
}

func (r *stepRun) now() time.Time { return r.e.clock.Now().UTC() }

func (r *stepRun) store() Store { return r.e.d.Store }

func (r *stepRun) event(ctx context.Context, typ, level, summary string, detail any) {
	raw, _ := json.Marshal(detail)
	_ = r.store().AppendCampaignEvent(ctx, r.id, typ, level, r.redactText(summary), raw, r.now())
}

func (r *stepRun) mark(name string, at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events[name] = at
}

// execute runs setup, then lanes (nil for a step-only run) with the during
// checks at their offsets, then the after checks, and always teardown, even
// after a failed step or a stop (AC-1). It reports whether every step passed.
func (r *stepRun) execute(ctx context.Context, lanes func(context.Context) error) bool {
	stable := context.WithoutCancel(ctx)
	r.start = r.now()
	ok := r.section(ctx, "setup", r.plan.Setup)
	if ok {
		var during, after []scenario.Step
		for _, st := range r.plan.Checks {
			if st.When == "during" {
				during = append(during, st)
			} else {
				after = append(after, st)
			}
		}
		laneStart := r.now()
		var wg sync.WaitGroup
		var dmu sync.Mutex
		for _, st := range during {
			wg.Go(func() {
				if !r.e.clock.SleepUntil(ctx, laneStart.Add(st.At)) {
					r.record(stable, stepResult{Section: "checks", Name: st.Name, Type: st.Type, Status: "skipped", Detail: "stopped before its offset"})
					return
				}
				if !r.run(ctx, "checks", st) {
					dmu.Lock()
					ok = false
					dmu.Unlock()
				}
			})
		}
		if lanes != nil {
			if err := lanes(ctx); err != nil {
				dmu.Lock()
				ok = false
				dmu.Unlock()
				r.event(stable, stepEvent, "error", "lanes: "+err.Error(), nil)
			}
		}
		wg.Wait()
		ok = r.section(ctx, "checks", after) && ok
	}
	return r.section(stable, "teardown", r.plan.Teardown) && ok && ctx.Err() == nil
}

// section runs steps in order and stops at the first failure or a stop;
// teardown runs every step whatever happened before (AC-1).
func (r *stepRun) section(ctx context.Context, name string, steps []scenario.Step) bool {
	ok := true
	skip := func(rest []scenario.Step, why string) {
		for _, st := range rest {
			r.record(context.WithoutCancel(ctx), stepResult{Section: name, Name: st.Name, Type: st.Type, Status: "skipped", Detail: why})
		}
	}
	for i, st := range steps {
		if ctx.Err() != nil {
			skip(steps[i:], "run stopped")
			return false
		}
		if !r.run(ctx, name, st) {
			ok = false
			if name != "teardown" {
				skip(steps[i+1:], "an earlier step failed")
				return false
			}
		}
	}
	return ok
}

// run executes one step and records its result.
func (r *stepRun) run(ctx context.Context, section string, st scenario.Step) bool {
	res := stepResult{Section: section, Name: st.Name, Type: st.Type}
	ev, detail, err := r.do(ctx, st)
	if err == nil && st.Between != nil {
		var gap time.Duration
		if gap, err = r.between(*st.Between); err == nil || gap > 0 {
			res.Gap = gap.String()
		}
	}
	res.Evidence, res.Detail, res.Status = ev, detail, "passed"
	if err != nil {
		res.Status, res.Detail = "failed", strings.TrimSpace(detail+" "+err.Error())
	}
	r.record(context.WithoutCancel(ctx), res)
	return err == nil
}

func (r *stepRun) record(ctx context.Context, res stepResult) {
	res.At, res.Detail = r.now(), r.redactText(res.Detail)
	r.mu.Lock()
	r.results = append(r.results, res)
	r.mu.Unlock()
	level := "info"
	if res.Status == "failed" {
		level = "error"
	}
	raw, _ := json.Marshal(res)
	_ = r.store().AppendCampaignEvent(ctx, r.id, stepEvent, level, fmt.Sprintf("%s %s: %s", res.Section, res.Name, res.Status), raw, res.At)
}

// between measures the gap between two recorded events (AC-8).
func (r *stepRun) between(b scenario.Between) (time.Duration, error) {
	r.mu.Lock()
	from, okF := r.events[b.From]
	to, okT := r.events[b.To]
	r.mu.Unlock()
	switch {
	case !okF:
		return 0, fmt.Errorf("event %s was not recorded", b.From)
	case !okT:
		return 0, fmt.Errorf("event %s was not recorded", b.To)
	}
	gap := to.Sub(from)
	if gap > b.Max {
		return gap, fmt.Errorf("gap %s to %s is %s, over %s", b.From, b.To, gap, b.Max)
	}
	return gap, nil
}

func (r *stepRun) do(ctx context.Context, st scenario.Step) (*stepEvidence, string, error) {
	switch st.Type {
	case scenario.StepCreateRule:
		return nil, "", r.createRule(ctx, st)
	case scenario.StepCreatePolicy:
		return nil, "", r.createPolicy(ctx, st)
	case scenario.StepSendAlert:
		return nil, "", r.sendAlert(ctx, st)
	case scenario.StepWaitUntil, scenario.StepCheckAlert, scenario.StepCheckTicket, scenario.StepCheckNotification:
		if st.Expect == nil || st.Expect.Alert == "" {
			return nil, "", nil // a between-only check
		}
		return r.check(ctx, st)
	case scenario.StepCleanup:
		if st, _ := r.restoreAll(ctx); st != domain.CleanupClean && st != domain.CleanupNotRequired {
			return nil, "", fmt.Errorf("cleanup %s", st)
		}
		return nil, "", nil
	case scenario.StepAPICall:
		return r.apiCall(ctx, st)
	}
	return nil, "", fmt.Errorf("unknown step type %q", st.Type)
}

// journal records a mutation before its request leaves (AC-3).
func (r *stepRun) journal(ctx context.Context, kind, object string, prior any) (int64, error) {
	raw, _ := json.Marshal(prior)
	return r.store().RecordMutation(context.WithoutCancel(ctx), domain.CampaignMutation{CampaignID: r.id, Kind: kind, ObjectID: object, Prior: raw, RecordedAt: r.now()})
}

// refused closes an intent whose request the server definitely refused, so
// nothing exists to clean up. An ambiguous failure stays open: teardown
// reconciles it by owned identity and never repeats the create (AC-4).
func (r *stepRun) refused(ctx context.Context, intent int64, err error) {
	if definite4xx(err) {
		_ = r.store().MarkMutationRestored(context.WithoutCancel(ctx), intent, r.now())
	}
}

func (r *stepRun) ownedName(step string) string { return r.prefix + step }

// createRule creates a correlation rule matching only the run's own
// labelled alerts (OSC-494 AC-7).
func (r *stepRun) createRule(ctx context.Context, st scenario.Step) error {
	name := r.ownedName(st.Name)
	match := map[string]string{"alertname": st.Rule.Alert}
	for k, v := range r.labels {
		match[k] = v
	}
	criteria := map[string]any{"match": match}
	switch st.Rule.Pattern {
	case "flood":
		criteria["min_count"] = max(st.Rule.MinCount, 1)
	case "threshold":
		criteria["distinct_label"], criteria["min_distinct_count"] = "device", max(st.Rule.MinCount, 1)
	case "persistence":
		criteria["unresolved_for_seconds"] = max(st.Rule.WindowSeconds, 1)
	}
	emit := map[string]string{}
	for k, v := range st.Rule.EmitLabels {
		emit[k] = v
	}
	for k, v := range r.labels {
		emit[k] = v
	}
	plan := compiler.RulePlan{Name: name, Pattern: st.Rule.Pattern, WindowSeconds: max(st.Rule.WindowSeconds, 60), GroupBy: st.Rule.GroupBy,
		MatchCriteria: criteria, EmitAlertName: st.Rule.EmitAlertName, EmitLabels: emit, Description: "CorrTest step rule; run=" + r.id}
	if plan.EmitAlertName == "" {
		plan.EmitLabels = nil
	}
	intent, err := r.journal(ctx, kindStepRule, name, map[string]string{"name": name})
	if err != nil {
		return err
	}
	if _, err := r.e.d.Steps.CreateRule(ctx, plan); err != nil {
		r.refused(ctx, intent, err)
		return fmt.Errorf("create rule %s: %w", name, err)
	}
	r.mark(st.Name+".created", r.now())
	return nil
}

// createPolicy creates and activates a resend policy whose condition limits
// it to the run's alerts.
func (r *stepRun) createPolicy(ctx context.Context, st scenario.Step) error {
	p := st.Policy
	nid, err := (&run{e: r.e, id: r.id}).notifierID(ctx, p.Notifier)
	if err != nil {
		return err
	}
	name := r.ownedName(st.Name)
	def := targetops.PolicyDefinition{NotifierID: nid, Name: name, Action: p.Action, Mode: p.Mode, MaxResends: p.MaxResends, Priority: 1, Enabled: false,
		Condition: fmt.Sprintf(`campaign_run == %q`, r.id)}
	if p.Interval > 0 {
		s := int(p.Interval / time.Second)
		def.IntervalSeconds = &s
	}
	if p.Every > 0 {
		e := p.Every
		def.EveryOccurrences = &e
	}
	intent, err := r.journal(ctx, kindStepPolicy, name, policyPrior{Name: name, NotifierID: nid, Action: p.Action})
	if err != nil {
		return err
	}
	lr := &run{e: r.e, id: r.id}
	var pol targetops.Policy
	if err := lr.withRevision(ctx, nid, p.Action, func(rev int) (int, error) {
		var err error
		pol, err = r.e.d.Target.CreateDraft(ctx, def, rev)
		return pol.Revision, err
	}); err != nil {
		r.refused(ctx, intent, err)
		return fmt.Errorf("draft policy %s: %w", name, err)
	}
	if err := lr.withRevision(ctx, nid, p.Action, func(rev int) (int, error) {
		got, err := r.e.d.Target.Activate(ctx, pol.ID, nid, p.Action, rev, activationWait)
		return got.Revision, err
	}); err != nil {
		return fmt.Errorf("activate policy %s: %w", name, err)
	}
	r.mark(st.Name+".active", r.now())
	return nil
}

// sendAlert posts one firing alert with the run labels; teardown resolves it.
func (r *stepRun) sendAlert(ctx context.Context, st scenario.Step) error {
	labels := map[string]string{"severity": "warning"}
	for k, v := range st.Alert.Labels {
		labels[k] = v
	}
	for k, v := range r.labels {
		labels[k] = v
	}
	if _, err := r.journal(ctx, kindStepAlert, st.Alert.Name, labels); err != nil {
		return err
	}
	at := r.now()
	status, err := r.e.d.Target.PostAlert(ctx, Alert{Name: st.Alert.Name, Labels: labels, StartsAt: at})
	if err != nil || status/100 != 2 {
		return fmt.Errorf("send alert %s: status %d: %v", st.Alert.Name, status, err)
	}
	r.mark(st.Name+".sent", at)
	return nil
}

// ownAlert is the newest History row of the run's alert named name.
func (r *stepRun) ownAlert(ctx context.Context, name string) (oscar.HistoryRecord, bool, error) {
	rows, err := r.e.d.Target.History(ctx, r.id, r.start.Add(-time.Minute), r.now().Add(time.Minute))
	if err != nil {
		return oscar.HistoryRecord{}, false, err
	}
	var best oscar.HistoryRecord
	found := false
	for _, row := range rows {
		if row.AlertName == name && row.Labels["campaign_run"] == r.id && (!found || row.CreatedAt.After(best.CreatedAt)) {
			best, found = row, true
		}
	}
	return best, found, nil
}

// check polls until the expectation holds or the timeout passes. On timeout
// it fails and records the last observed state (AC-7).
func (r *stepRun) check(ctx context.Context, st scenario.Step) (*stepEvidence, string, error) {
	timeout := st.Timeout
	if timeout <= 0 {
		timeout = stepDefaultTimeout
	}
	deadline := r.now().Add(timeout)
	last := "nothing observed"
	for {
		ev, state, done, err := r.observe(ctx, st)
		if done || err != nil {
			return ev, state, err
		}
		if state != "" {
			last = state
		}
		if !r.now().Before(deadline) {
			return ev, "", fmt.Errorf("not met within %s; last observed: %s", timeout, last)
		}
		if !r.e.clock.SleepUntil(ctx, r.now().Add(stepPoll)) {
			return ev, "", fmt.Errorf("stopped; last observed: %s", last)
		}
	}
}

// observe reads the target once. done reports the expectation met; a read
// error is a state to retry, not a failure.
func (r *stepRun) observe(ctx context.Context, st scenario.Step) (*stepEvidence, string, bool, error) {
	x := st.Expect
	row, found, err := r.ownAlert(ctx, x.Alert)
	switch {
	case err != nil:
		return nil, "History read failed: " + err.Error(), false, nil
	case !found:
		return nil, "alert " + x.Alert + " not in History", false, nil
	}
	state := fmt.Sprintf("alert %s status=%s ticket=%q", x.Alert, row.Status, row.TicketID)
	r.mark(st.Name+".seen", row.CreatedAt)
	needTicket := x.Ticketed || st.Type == scenario.StepCheckTicket
	if needTicket && row.TicketID == "" {
		return nil, state, false, nil
	}
	switch st.Type {
	case scenario.StepCheckTicket:
		c, ok, err := r.e.d.Steps.FindCase(ctx, row.TicketID)
		if err != nil {
			return nil, state + "; case read failed: " + err.Error(), false, nil
		}
		if !ok {
			return nil, state + "; case not found", false, nil
		}
		if at, err := time.Parse(time.RFC3339, c.CreatedAt); err == nil {
			r.mark(st.Name+".opened", at)
		}
		state = fmt.Sprintf("%s; case %s status=%s comments=%d", state, c.ID, c.Status, len(c.Comments))
		raw, _ := json.Marshal(c)
		ev := r.capture(raw, nil)
		if len(c.Comments) < x.Comments {
			return &ev, state, false, nil
		}
		if x.Comments > 0 {
			if at, err := time.Parse(time.RFC3339, c.Comments[x.Comments-1].CreatedAt); err == nil {
				r.mark(st.Name+".comment", at)
			}
		}
		return &ev, state, true, nil
	case scenario.StepCheckNotification:
		n, err := r.e.d.Steps.Notifications(ctx, row.Fingerprint, r.start.Add(-time.Minute), r.now().Add(time.Minute))
		if err != nil {
			return nil, state + "; notification audit failed: " + err.Error(), false, nil
		}
		state = fmt.Sprintf("%s; notifications=%d", state, n)
		if n < max(x.Notifications, 1) {
			return nil, state, false, nil
		}
		r.mark(st.Name+".notified", r.now())
	}
	return nil, state, true, nil
}

// expand puts the run's owned identity into an api-call's path and body.
func (r *stepRun) expand(req scenario.Request) (string, any) {
	path := strings.ReplaceAll(req.Path, "{prefix}", r.prefix)
	if req.Body == nil {
		return path, nil
	}
	raw, _ := json.Marshal(req.Body)
	raw = bytes.ReplaceAll(raw, []byte("{prefix}"), []byte(r.prefix))
	raw = bytes.ReplaceAll(raw, []byte("{run}"), []byte(r.id))
	return path, json.RawMessage(raw)
}

// apiCall sends a raw request. A global effect saves the prior value first
// (OSC-494 AC-6); the journal holds the declared cleanup before the request
// leaves (AC-3).
func (r *stepRun) apiCall(ctx context.Context, st scenario.Step) (*stepEvidence, string, error) {
	c := st.Call
	prior := stepCallPrior{Cleanup: *c.Cleanup}
	kind := kindStepCall
	if st.Effect == scenario.EffectGlobal {
		path, body := r.expand(*c.Prior)
		status, raw, err := r.e.d.Steps.Call(ctx, c.Prior.Method, path, body)
		if err != nil || status/100 != 2 {
			return nil, "", fmt.Errorf("read prior value: status %d: %v", status, err)
		}
		kind, prior.Prior, prior.PriorRead = kindStepSetting, raw, c.Prior
	}
	intent, err := r.journal(ctx, kind, st.Name, prior)
	if err != nil {
		return nil, "", err
	}
	path, body := r.expand(scenario.Request{Method: c.Method, Path: c.Path, Body: c.Body})
	status, raw, err := r.e.d.Steps.Call(ctx, c.Method, path, body)
	ev := r.capture(raw, c.SecretOutputs)
	if c.CredentialProducing && len(c.SecretOutputs) == 0 { // validation forbids it; never store such a body
		ev = r.withhold(len(raw), "credential-producing response without secret outputs")
	}
	r.mark(st.Name+".done", r.now())
	if err != nil {
		r.refused(ctx, intent, err)
		return &ev, fmt.Sprintf("status %d", status), err
	}
	return &ev, fmt.Sprintf("status %d", status), nil
}

// restoreAll restores every open step mutation, newest first, and reports
// CLEAN only when each restore was verified; DIRTY when the target answered
// but the object remains; UNKNOWN when it could not be verified (AC-4).
func (r *stepRun) restoreAll(ctx context.Context) (domain.CleanupStatus, []string) {
	ctx = context.WithoutCancel(ctx)
	open, err := r.store().OpenMutations(ctx, r.id)
	if err != nil {
		return domain.CleanupUnknown, []string{r.redactText("open mutations: " + err.Error())}
	}
	open = slices.DeleteFunc(open, func(m domain.CampaignMutation) bool { return !isStepKind(m.Kind) })
	if len(open) == 0 {
		return domain.CleanupNotRequired, nil
	}
	unknown, dirty := false, []string{}
	for i := len(open) - 1; i >= 0; i-- {
		m := open[i]
		verified, err := r.restore(ctx, m)
		switch {
		case err == nil && verified:
			_ = r.store().MarkMutationRestored(ctx, m.ID, r.now())
			r.event(ctx, "campaign.restore", "info", fmt.Sprintf("restored %s %s", m.Kind, m.ObjectID), map[string]string{"kind": m.Kind, "object": m.ObjectID})
		case err == nil:
			dirty = append(dirty, fmt.Sprintf("%s %s still present", m.Kind, m.ObjectID))
		default:
			unknown = unknown || !answered(err)
			if answered(err) {
				dirty = append(dirty, fmt.Sprintf("%s %s: %v", m.Kind, m.ObjectID, err))
			} else {
				dirty = append(dirty, fmt.Sprintf("%s %s unverified: %v", m.Kind, m.ObjectID, err))
			}
		}
	}
	for i, d := range dirty {
		dirty[i] = r.redactText(d) // persisted in the card and dirty list (AC-5)
		r.event(ctx, "campaign.cleanup", "error", dirty[i], nil)
	}
	switch {
	case unknown:
		return domain.CleanupUnknown, dirty
	case len(dirty) > 0:
		return domain.CleanupDirty, dirty
	}
	return domain.CleanupClean, nil
}

// answered reports an error carrying a server answer (the object state is
// known); a transport failure leaves it unknown.
func answered(err error) bool {
	var me *oscar.MachineError
	return errors.As(err, &me) && me.StatusCode != 0
}

// restore undoes one journal entry by owned identity and verifies it.
func (r *stepRun) restore(ctx context.Context, m domain.CampaignMutation) (bool, error) {
	switch m.Kind {
	case kindStepRule:
		ids, err := r.e.d.Steps.FindRules(ctx, m.ObjectID)
		if err != nil {
			return false, err
		}
		for _, id := range ids {
			if err := r.e.d.Steps.DeleteRule(ctx, id); err != nil {
				return false, err
			}
		}
		left, err := r.e.d.Steps.FindRules(ctx, m.ObjectID)
		return err == nil && len(left) == 0, err
	case kindStepPolicy:
		var p policyPrior
		if err := json.Unmarshal(m.Prior, &p); err != nil {
			return false, err
		}
		lr := &run{e: r.e, id: r.id}
		if err := lr.removeByName(ctx, p); err != nil {
			return false, err
		}
		items, err := r.e.d.Target.ListPolicies(ctx, p.NotifierID, p.Action, p.Name)
		if err != nil {
			return false, err
		}
		return !slices.ContainsFunc(items, func(it targetops.PolicyItem) bool { return it.Name == p.Name }), nil
	case kindStepAlert:
		rows, err := r.e.d.Target.History(ctx, r.id, m.RecordedAt.Add(-time.Minute), r.now().Add(time.Minute))
		if err != nil {
			return false, err
		}
		for _, row := range rows {
			if row.AlertName != m.ObjectID || row.Labels["campaign_run"] != r.id || strings.EqualFold(row.Status, "resolved") {
				continue
			}
			req, err := oscar.BuildHistoryResolve(row, r.id)
			if err != nil {
				return false, err
			}
			if status, err := r.e.d.Target.PostAlertGroup(ctx, req); err != nil || status/100 != 2 {
				return false, fmt.Errorf("resolve %s: status %d: %v", row.AlertName, status, err)
			}
		}
		return true, nil
	case kindStepCall, kindStepSetting:
		var p stepCallPrior
		if err := json.Unmarshal(m.Prior, &p); err != nil {
			return false, err
		}
		path, body := r.expand(p.Cleanup)
		if body == nil && len(p.Prior) > 0 {
			body = p.Prior
		}
		status, _, err := r.e.d.Steps.Call(ctx, p.Cleanup.Method, path, body)
		if err != nil && status != 404 {
			return false, err
		}
		if m.Kind == kindStepCall || p.PriorRead == nil {
			return true, nil
		}
		readPath, _ := r.expand(*p.PriorRead)
		_, now, err := r.e.d.Steps.Call(ctx, p.PriorRead.Method, readPath, nil)
		if err != nil {
			return false, err
		}
		same := jsonEqual(now, p.Prior)
		r.event(ctx, "campaign.restore", map[bool]string{true: "info", false: "error"}[same], "global setting "+m.ObjectID+" restore read back",
			map[string]any{"step": m.ObjectID, "matches_prior": same, "prior": r.capture(p.Prior, nil), "after": r.capture(now, nil)})
		return same, nil
	}
	return false, fmt.Errorf("unknown step mutation kind %q", m.Kind)
}

func jsonEqual(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	ja, _ := json.Marshal(x)
	jb, _ := json.Marshal(y)
	return bytes.Equal(ja, jb)
}

// isStepKind reports a journal entry the step executor restores.
func isStepKind(kind string) bool { return strings.HasPrefix(kind, "step_") }

// SharesTargets marks the engine as running step-only scenarios without
// lane preparation, so owned step-only runs share a target (OSC-494 AC-2).
func (e *Engine) SharesTargets() {}

var _ runtime.TargetSharer = (*Engine)(nil)

// runSteps runs a scenario with steps. A step-only scenario needs no
// worker, sink, SNOW or lane prechecks (AC-2). Mixed scenarios run in
// runCampaign through executeWithSteps.
func (e *Engine) runSteps(ctx context.Context, id string, o runtime.CampaignOptions) error {
	stable := context.WithoutCancel(ctx)
	now := e.clock.Now().UTC()
	sc, _ := json.Marshal(o.Scenario)
	if err := e.d.Store.AppendCampaignEvent(stable, id, scenarioEvent, "info", "campaign scenario recorded", sc, now); err != nil {
		return err
	}
	if err := e.d.Store.AppendCampaignEvent(stable, id, bindingEvent, "info", "campaign target binding recorded",
		mustJSON(targetBinding{TargetID: e.d.TargetID, IngestURL: e.d.IngestURL}), now); err != nil {
		return err
	}
	why := ""
	switch {
	case e.d.Steps == nil:
		why = "step executor not wired"
	case o.PrecheckOnly:
		why = "step-only scenarios have no lane prechecks"
	}
	detail := mustJSON(map[string]any{"stepOnly": o.Scenario.Steps.StepOnly, "reason": why})
	if err := e.d.Store.RecordPrecheck(stable, id, domain.PrecheckResult{Passed: why == "", Detail: detail, At: now}); err != nil {
		return fmt.Errorf("record pre-checks: %w", err)
	}
	if why != "" {
		v := domain.VerdictError
		if o.PrecheckOnly {
			v = domain.VerdictPass
		}
		return e.d.Store.CompleteCampaign(stable, id, v, domain.CleanupNotRequired, false, nil, mustJSON(map[string]string{"reason": why}), now)
	}
	if err := e.d.Store.TransitionCampaign(stable, id, domain.CampaignRunning, now, "step-only run: no lane prechecks"); err != nil {
		return err
	}
	sr := newStepRun(e, id, o)
	ok := sr.execute(ctx, nil)
	verdict := domain.VerdictFail
	switch {
	case ctx.Err() != nil:
		verdict = domain.VerdictInconclusive
	case ok:
		verdict = domain.VerdictPass
	}
	return e.finishSteps(stable, id, verdict, "", sr)
}

// finishSteps moves the run to CLEANING_UP, restores the step journal and
// completes it. sr is nil on recovery (no results, a fresh executor).
func (e *Engine) finishSteps(ctx context.Context, id string, v domain.Verdict, why string, sr *stepRun) error {
	ctx = context.WithoutCancel(ctx)
	c, err := e.d.Store.GetCampaign(ctx, id)
	if err != nil {
		return err
	}
	path := map[domain.CampaignStatus][]domain.CampaignStatus{
		domain.CampaignRunning:    {domain.CampaignDraining, domain.CampaignCleaningUp},
		domain.CampaignStopping:   {domain.CampaignDraining, domain.CampaignCleaningUp},
		domain.CampaignRecovering: {domain.CampaignCleaningUp},
	}[c.Status]
	for _, next := range path {
		if err := e.d.Store.TransitionCampaign(ctx, id, next, e.clock.Now().UTC(), "step run cleanup"); err != nil {
			return err
		}
	}
	if sr == nil {
		s, _ := (&run{e: e, id: id}).recordedScenario(ctx)
		sr = newStepRun(e, id, runtime.CampaignOptions{Scenario: s})
	}
	cleanup, dirty := sr.restoreAll(ctx)
	sr.mu.Lock()
	results := append([]stepResult(nil), sr.results...)
	sr.mu.Unlock()
	card := mustJSON(map[string]any{"verdict": v, "steps": results, "cleanup": cleanup, "dirty": dirty, "reason": why})
	return e.d.Store.CompleteCampaign(ctx, id, v, cleanup, false, card, card, e.clock.Now().UTC())
}

// refuse completes a lane campaign the engine cannot run, before any
// mutation, naming the missing collaborator.
func (e *Engine) refuse(ctx context.Context, id, why string) error {
	now := e.clock.Now().UTC()
	_ = e.d.Store.RecordPrecheck(ctx, id, domain.PrecheckResult{Passed: false, Detail: mustJSON(map[string]string{"reason": why}), At: now})
	return e.d.Store.CompleteCampaign(ctx, id, domain.VerdictError, domain.CleanupNotRequired, false, nil, mustJSON(map[string]string{"reason": why}), now)
}

// executeWithSteps runs a scenario with lanes and steps (AC-1): setup, then
// the lane phases with the during checks; once the lanes drain, before lane
// cleanup, the after checks and teardown. Teardown always runs; a failed
// step fails the run.
func (r *run) executeWithSteps(ctx context.Context) error {
	stopped, stepsDone, laneErr := make(chan struct{}), make(chan bool, 1), make(chan error, 1)
	r.lanesStopped = func() { close(stopped); r.stepsFailed = !<-stepsDone }
	started := false
	ok := r.steps.execute(ctx, func(ctx context.Context) error {
		started = true
		go func() { laneErr <- r.execute(ctx) }()
		select {
		case <-stopped: // the lanes drained; finishAfterDrain waits for the steps
			return nil
		case err := <-laneErr: // ended without cleanup (runtime closing)
			laneErr <- err
			return err
		}
	})
	if !started { // setup failed or the run stopped: no traffic was sent
		r.lanesStopped = nil
		stable := context.WithoutCancel(ctx)
		if ctx.Err() != nil {
			return r.abort(ctx, "setup not finished")
		}
		if err := r.transition(stable, domain.CampaignDraining, "a setup step failed"); err != nil {
			return err
		}
		return r.finishAfterDrain(stable, domain.VerdictFail, "a setup step failed")
	}
	stepsDone <- ok
	return <-laneErr
}
