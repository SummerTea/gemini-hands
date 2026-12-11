package tools

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/luckfu/gemini-hands/internal/runtime"
	"github.com/luckfu/gemini-hands/internal/toolerr"
)

// PlanIn is the input for manage_plan.
type PlanIn struct {
	Action   string             `json:"Action"`
	Goal     string             `json:"Goal,omitempty"`
	Steps    []runtime.PlanStep `json:"Steps,omitempty"`
	Findings []string           `json:"Findings,omitempty"`
}

func mountPlanTool(server *mcp.Server, rt *runtime.Runtime) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "manage_plan",
		Description: "Set, read, or clear a session-scoped checklist and checkpoint findings (visible on the /web audit page). Use on multi-step tasks to anchor phases (explore -> plan -> implement -> verify) and key discoveries without losing track across long chats.",
		Annotations: safeStateHints(rt, "Manage Session Plan"),
		InputSchema: schema([]string{"Action"},
			enumProp{"Action", "string", "Operation to perform on the session plan.", []string{"set", "get", "clear"}},
			prop{"Goal", "string", "Short description of the overall task goal (used with set)."},
			rawProp{
				name: "Steps",
				def: map[string]any{
					"type":        "array",
					"description": "Ordered checklist steps (used with set).",
					"items": map[string]any{
						"type":     "object",
						"required": []string{"Title", "Status"},
						"properties": map[string]any{
							"Title": map[string]any{"type": "string", "description": "Short imperative step title."},
							"Status": map[string]any{
								"type":        "string",
								"enum":        []string{"pending", "in_progress", "done", "skipped", "failed"},
								"description": "Current status of this step.",
							},
							"Note": map[string]any{"type": "string", "description": "Optional brief progress or result note."},
						},
					},
				},
			},
			rawProp{
				name: "Findings",
				def: map[string]any{
					"type":        "array",
					"description": "Short durable checkpoint discoveries to remember across turns (used with set).",
					"items":       map[string]any{"type": "string"},
				},
			},
		),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in PlanIn) (*mcp.CallToolResult, any, error) {
		sid := bindSession(rt, req)
		text, err := ManagePlan(rt, sid, in)
		if err != nil {
			recordCall(rt, sid, "manage_plan", in, "", err)
			return nil, nil, err
		}
		return textResultRecorded(rt, sid, "", "manage_plan", in, text), nil, nil
	})
}

// ManagePlan updates, reads, or clears the session plan.
func ManagePlan(rt *runtime.Runtime, sessionID string, in PlanIn) (string, error) {
	if rt == nil {
		return "", toolerr.New("runtime unavailable")
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "set":
		plan, err := rt.PlanSet(sessionID, in.Goal, in.Steps, in.Findings)
		if err != nil {
			return "", err
		}
		b, err := json.Marshal(plan)
		if err != nil {
			return "", err
		}
		return string(b), nil
	case "get":
		plan, ok := rt.PlanGet(sessionID)
		if !ok {
			return `{"active":false}`, nil
		}
		b, err := json.Marshal(plan)
		if err != nil {
			return "", err
		}
		return string(b), nil
	case "clear":
		if rt.PlanClear(sessionID) {
			return "Cleared session plan", nil
		}
		return "No active session plan", nil
	default:
		return "", toolerr.New("Action must be set, get, or clear")
	}
}
