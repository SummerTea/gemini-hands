package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/luckfu/gemini-hands/internal/runtime"
	"github.com/luckfu/gemini-hands/internal/toolerr"
)

// SessionMemoryIn is the input for session_memory.
type SessionMemoryIn struct {
	Action string `json:"Action"`
	Key    string `json:"Key,omitempty"`
	Value  string `json:"Value,omitempty"`
}

func mountMemoryTool(server *mcp.Server, rt *runtime.Runtime) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "session_memory",
		Description: "Store, inspect, or delete in-memory scratchpad values for this session without touching workspace files. Shared with mem.set/mem.get inside execute so large scan results can stay server-side while only concise summaries enter chat context.",
		Annotations: safeStateHints(rt, "Session Memory"),
		InputSchema: schema([]string{"Action"},
			enumProp{"Action", "string", "Operation to perform on session memory.", []string{"get", "set", "delete", "list", "clear"}},
			prop{"Key", "string", "Entry key. Required for get, set, and delete."},
			prop{"Value", "string", "Value to store for set. Valid JSON is stored as structured JSON; plain text is stored as a JSON string."},
		),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in SessionMemoryIn) (*mcp.CallToolResult, any, error) {
		sid := bindSession(rt, req)
		text, err := SessionMemory(rt, sid, in)
		if err != nil {
			recordCall(rt, sid, "session_memory", in, "", err)
			return nil, nil, err
		}
		return textResultRecorded(rt, sid, "", "session_memory", in, text), nil, nil
	})
}

// SessionMemory runs one session_memory operation.
func SessionMemory(rt *runtime.Runtime, sessionID string, in SessionMemoryIn) (string, error) {
	if rt == nil {
		return "", toolerr.New("runtime unavailable")
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "set":
		raw := json.RawMessage(strings.TrimSpace(in.Value))
		if len(raw) == 0 || !json.Valid(raw) {
			encoded, err := json.Marshal(in.Value)
			if err != nil {
				return "", err
			}
			raw = encoded
		}
		n, err := rt.MemorySet(sessionID, in.Key, raw)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Stored %q (%d bytes)", strings.TrimSpace(in.Key), n), nil
	case "get":
		if strings.TrimSpace(in.Key) == "" {
			return "", toolerr.New("Key is required for get")
		}
		raw, ok := rt.MemoryGet(sessionID, in.Key)
		if !ok {
			return fmt.Sprintf("Key %q not found", strings.TrimSpace(in.Key)), nil
		}
		var plain string
		if json.Unmarshal(raw, &plain) == nil {
			return plain, nil
		}
		return string(raw), nil
	case "delete":
		if strings.TrimSpace(in.Key) == "" {
			return "", toolerr.New("Key is required for delete")
		}
		if rt.MemoryDelete(sessionID, in.Key) {
			return fmt.Sprintf("Deleted %q", strings.TrimSpace(in.Key)), nil
		}
		return fmt.Sprintf("Key %q not found", strings.TrimSpace(in.Key)), nil
	case "list":
		metas := rt.MemoryList(sessionID)
		if len(metas) == 0 {
			return `{"keys":[],"total_bytes":0}`, nil
		}
		total := 0
		for _, m := range metas {
			total += m.Bytes
		}
		b, err := json.Marshal(map[string]any{
			"keys":        metas,
			"total_bytes": total,
		})
		if err != nil {
			return "", err
		}
		return string(b), nil
	case "clear":
		n := rt.MemoryClear(sessionID)
		return fmt.Sprintf("Cleared %d session memory entries", n), nil
	default:
		return "", toolerr.New("Action must be get, set, delete, list, or clear")
	}
}
