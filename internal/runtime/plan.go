package runtime

import (
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/luckfu/gemini-hands/internal/toolerr"
)

const (
	maxPlanSteps    = 25
	maxPlanFindings = 25
	maxPlanRunes    = 300
)

// PlanStep is one tracked step in a session checklist.
type PlanStep struct {
	Title  string `json:"Title"`
	Status string `json:"Status"`
	Note   string `json:"Note,omitempty"`
}

// Plan holds a session scope's active staged plan and durable checkpoint findings.
type Plan struct {
	SessionID string     `json:"session_id"`
	Goal      string     `json:"goal,omitempty"`
	Steps     []PlanStep `json:"steps"`
	Findings  []string   `json:"findings,omitempty"`
	UpdatedAt string     `json:"updated_at"`
}

var validPlanStatuses = map[string]struct{}{
	"pending": {}, "in_progress": {}, "done": {}, "skipped": {}, "failed": {},
}

// PlanSet replaces the active plan and findings for sessionID's claim scope.
func (rt *Runtime) PlanSet(sessionID, goal string, steps []PlanStep, findings []string) (Plan, error) {
	if rt == nil {
		return Plan{}, toolerr.New("runtime unavailable")
	}
	if len(steps) > maxPlanSteps {
		return Plan{}, toolerr.Newf("plan has %d steps (max %d)", len(steps), maxPlanSteps)
	}
	if len(findings) > maxPlanFindings {
		return Plan{}, toolerr.Newf("plan has %d findings (max %d)", len(findings), maxPlanFindings)
	}
	cleanSteps := make([]PlanStep, 0, len(steps))
	for _, st := range steps {
		title := clipPlanText(strings.TrimSpace(st.Title), maxPlanRunes)
		if title == "" {
			return Plan{}, toolerr.New("every plan step requires a non-empty Title")
		}
		status := strings.ToLower(strings.TrimSpace(st.Status))
		if status == "" {
			status = "pending"
		}
		if _, ok := validPlanStatuses[status]; !ok {
			return Plan{}, toolerr.Newf("invalid step status %q (must be pending, in_progress, done, skipped, or failed)", st.Status)
		}
		cleanSteps = append(cleanSteps, PlanStep{
			Title:  title,
			Status: status,
			Note:   clipPlanText(strings.TrimSpace(st.Note), maxPlanRunes),
		})
	}
	cleanFindings := make([]string, 0, len(findings))
	for _, f := range findings {
		trimmed := clipPlanText(strings.TrimSpace(f), maxPlanRunes)
		if trimmed != "" {
			cleanFindings = append(cleanFindings, trimmed)
		}
	}
	cleanGoal := clipPlanText(strings.TrimSpace(goal), maxPlanRunes)
	if cleanGoal == "" && len(cleanSteps) == 0 && len(cleanFindings) == 0 {
		return Plan{}, toolerr.New("plan requires Goal, Steps, or Findings")
	}

	_ = rt.Session(sessionID)
	now := time.Now()
	stamp := now.Format("15:04:05")

	rt.mu.Lock()
	defer rt.mu.Unlock()
	scope, s := rt.scopeKeyLocked(sessionID)
	plan := Plan{
		SessionID: displayScope(scope),
		Goal:      cleanGoal,
		Steps:     cleanSteps,
		Findings:  cleanFindings,
		UpdatedAt: stamp,
	}
	if rt.plans == nil {
		rt.plans = make(map[string]*Plan)
	}
	cp := clonePlan(plan)
	rt.plans[scope] = &cp
	if s != nil {
		s.lastSeen = now
	}
	return clonePlan(plan), nil
}

// PlanGet returns the current plan for sessionID's claim scope.
func (rt *Runtime) PlanGet(sessionID string) (Plan, bool) {
	if rt == nil {
		return Plan{}, false
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	scope, s := rt.scopeKeyLocked(sessionID)
	p := rt.plans[scope]
	if p == nil {
		return Plan{}, false
	}
	if s != nil {
		s.lastSeen = time.Now()
	}
	return clonePlan(*p), true
}

// PlanClear clears the active plan for sessionID's claim scope and reports whether one existed.
func (rt *Runtime) PlanClear(sessionID string) bool {
	if rt == nil {
		return false
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	scope, s := rt.scopeKeyLocked(sessionID)
	if rt.plans[scope] == nil {
		return false
	}
	delete(rt.plans, scope)
	if s != nil {
		s.lastSeen = time.Now()
	}
	return true
}

// ActivePlans returns a sorted snapshot of all active plans for the audit UI.
func (rt *Runtime) ActivePlans() []Plan {
	if rt == nil {
		return nil
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	var out []Plan
	for _, p := range rt.plans {
		if p != nil {
			out = append(out, clonePlan(*p))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return out
}

func clonePlan(p Plan) Plan {
	cp := p
	if len(p.Steps) > 0 {
		cp.Steps = append([]PlanStep(nil), p.Steps...)
	}
	if len(p.Findings) > 0 {
		cp.Findings = append([]string(nil), p.Findings...)
	}
	return cp
}

func clipPlanText(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes]) + "…"
}
