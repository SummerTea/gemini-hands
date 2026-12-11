package tools

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/luckfu/gemini-hands/internal/runtime"
)

func TestCapToolOutputPreservesUTF8(t *testing.T) {
	small := "hello 世界 🚀"
	if got := capToolOutput(small); got != small {
		t.Fatalf("small string modified: %q", got)
	}
	exact := strings.Repeat("x", maxToolOutputBytes)
	if got := capToolOutput(exact); got != exact {
		t.Fatalf("exact boundary string modified: len=%d", len(got))
	}

	for _, unit := range []string{"a", "中", "🚀", "a中🚀"} {
		big := strings.Repeat(unit, maxToolOutputBytes+1)
		got := capToolOutput(big)
		if len(got) > maxToolOutputBytes {
			t.Fatalf("unit %q exceeded cap: len=%d", unit, len(got))
		}
		if !utf8.ValidString(got) {
			t.Fatalf("unit %q produced invalid UTF-8", unit)
		}
		if !strings.Contains(got, "output truncated at 64 KB") {
			t.Fatalf("unit %q missing truncation notice", unit)
		}
	}
}

func TestGuideTextModes(t *testing.T) {
	if got := guideText("seatbelt"); !strings.Contains(got, "Seatbelt") || strings.Contains(got, "retried with Confirm") {
		t.Fatalf("unexpected seatbelt guide: %s", got)
	}
	if got := guideText("bwrap"); !strings.Contains(got, "bubblewrap") || !strings.Contains(got, "/tmp") || strings.Contains(got, "retried with Confirm") {
		t.Fatalf("unexpected bwrap guide: %s", got)
	}
	if got := guideText("none"); !strings.Contains(got, "Confirm") {
		t.Fatalf("unexpected fallback guide: %s", got)
	}
	if got := guideTextFor("none", true); !strings.Contains(got, "YOLO mode is active") || strings.Contains(got, "retried with Confirm") {
		t.Fatalf("unexpected YOLO none guide: %s", got)
	}
	if got := guideTextFor("seatbelt", true); !strings.Contains(got, "Seatbelt") || !strings.Contains(got, "YOLO mode is active") || strings.Contains(got, "retried with Confirm") {
		t.Fatalf("unexpected YOLO seatbelt guide: %s", got)
	}
	if got := guideText("none"); !strings.Contains(got, "same client share those claims") || !strings.Contains(got, "Local and stdio") {
		t.Fatalf("guide missing oauth claim sharing: %s", got)
	}
	for _, mode := range []string{"seatbelt", "none"} {
		got := guideText(mode)
		if !strings.Contains(got, "prefer this MCP server's tools") || !strings.Contains(got, "configured workspace") || !strings.Contains(got, "workspace_context") {
			t.Fatalf("expected workspace-first guidance in %s guide: %s", mode, got)
		}
		if mode == "none" && strings.Contains(got, "/tmp") {
			t.Fatalf("static none guide must not embed host paths: %s", got)
		}
	}
	noneGuide := guideText("none")
	if !strings.Contains(noneGuide, "Prefer edit_file") || !strings.Contains(noneGuide, "Use write_file mainly for creating new files") {
		t.Fatalf("expected edit_file preference guidance in guide: %s", noneGuide)
	}
}

func TestClaimOwnerFromBearerToken(t *testing.T) {
	rt := runtime.New(1000, t.TempDir())
	if got := claimOwner(rt, bearerRequest("good")); got != "" {
		t.Fatalf("lookup unset should not share, got %q", got)
	}
	rt.SetClaimOwnerLookup(func(token string) string {
		if token == "good" {
			return "client:gemini"
		}
		return ""
	})
	if got := claimOwner(rt, bearerRequest("good")); got != "client:gemini" {
		t.Fatalf("owner %q", got)
	}
	if got := claimOwner(rt, bearerRequest("other")); got != "" {
		t.Fatalf("unknown token owner %q", got)
	}
	if got := claimOwner(rt, &mcp.CallToolRequest{}); got != "" {
		t.Fatalf("missing extra owner %q", got)
	}
	if got := claimOwner(rt, nil); got != "" {
		t.Fatalf("nil request owner %q", got)
	}

	root := t.TempDir()
	rt = runtime.New(1000, root)
	rt.SetClaimOwnerLookup(func(token string) string {
		if token == "good" {
			return "client:gemini"
		}
		return ""
	})
	path := filepath.Join(root, "shared.txt")
	if _, err := WriteFile(rt, rt.Session("session-one", claimOwner(rt, bearerRequest("good"))).ID, WriteFileIn{Path: path, Content: "a"}); err != nil {
		t.Fatal(err)
	}
	later := rt.Session("session-two", claimOwner(rt, bearerRequest("good")))
	if _, err := EditFile(rt, later.ID, EditFileIn{Path: path, Target: "a", Replacement: "b"}); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil || string(body) != "b" {
		t.Fatalf("file %q err %v", body, err)
	}
	stranger := rt.Session("session-three", claimOwner(rt, bearerRequest("other")))
	if _, err := WriteFile(rt, stranger.ID, WriteFileIn{Path: path, Content: "c", Overwrite: true}); err == nil || !strings.Contains(err.Error(), "claimed") {
		t.Fatalf("different or missing owner should be blocked, got %v", err)
	}
	local := rt.Session("session-four")
	if _, err := WriteFile(rt, local.ID, WriteFileIn{Path: path, Content: "d", Overwrite: true}); err == nil || !strings.Contains(err.Error(), "claimed") {
		t.Fatalf("session without an owner should be blocked, got %v", err)
	}
}

func TestRecordCallPreservesWriteFileFlagsBeforeContent(t *testing.T) {
	rt := runtime.New(1000, t.TempDir())
	recordCall(rt, "s1", "write_file", WriteFileIn{
		Path:      "/work/progress.md",
		Overwrite: true,
		Content:   strings.Repeat("a", 1000),
	}, "Wrote", nil)
	recordCall(rt, "s1", "write_file", WriteFileIn{
		Path:    "/work/log.md",
		Append:  true,
		Content: strings.Repeat("b", 1000),
	}, "Wrote", nil)

	act := rt.Activity()
	if len(act) != 2 {
		t.Fatalf("expected 2 activity entries, got %d", len(act))
	}
	if !strings.Contains(act[0].Args, `"Overwrite":true`) {
		t.Fatalf("expected Overwrite:true to survive arg clipping, got %q", act[0].Args)
	}
	if !strings.Contains(act[1].Args, `"Append":true`) {
		t.Fatalf("expected Append:true to survive arg clipping, got %q", act[1].Args)
	}
}

func bearerRequest(token string) *mcp.CallToolRequest {
	return &mcp.CallToolRequest{
		Extra: &mcp.RequestExtra{
			Header: http.Header{"Authorization": []string{"Bearer " + token}},
		},
	}
}

func TestOutlineMemoryAndPlanToolsAndDispatch(t *testing.T) {
	root := t.TempDir()
	goPath := filepath.Join(root, "app.go")
	if err := os.WriteFile(goPath, []byte("package app\n\nfunc Hello(name string) string { return name }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rt := runtime.New(1000, root)

	// 1. code_outline via Dispatch
	out, err := Dispatch(rt, "s1", "code_outline", map[string]any{"Path": goPath})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "func Hello(name string) string") {
		t.Fatalf("unexpected outline: %s", out)
	}

	// 2. session_memory via Dispatch (JSON + plain text + isolation)
	if _, err := Dispatch(rt, "s1", "session_memory", map[string]any{"Action": "set", "Key": "scan", "Value": `{"hits":3}`}); err != nil {
		t.Fatal(err)
	}
	if _, err := Dispatch(rt, "s1", "session_memory", map[string]any{"Action": "set", "Key": "note", "Value": "plain text"}); err != nil {
		t.Fatal(err)
	}
	gotScan, err := Dispatch(rt, "s1", "session_memory", map[string]any{"Action": "get", "Key": "scan"})
	if err != nil || gotScan != `{"hits":3}` {
		t.Fatalf("gotScan=%q err=%v", gotScan, err)
	}
	gotNote, err := Dispatch(rt, "s1", "session_memory", map[string]any{"Action": "get", "Key": "note"})
	if err != nil || gotNote != "plain text" {
		t.Fatalf("gotNote=%q err=%v", gotNote, err)
	}
	otherScan, err := Dispatch(rt, "s2", "session_memory", map[string]any{"Action": "get", "Key": "scan"})
	if err != nil || !strings.Contains(otherScan, "not found") {
		t.Fatalf("memory leaked to s2: %q err=%v", otherScan, err)
	}

	// 3. manage_plan via Dispatch
	planText, err := Dispatch(rt, "s1", "manage_plan", map[string]any{
		"Action": "set",
		"Goal":   "Refactor auth",
		"Steps": []map[string]any{
			{"Title": "Inspect routes", "Status": "done"},
			{"Title": "Update middleware", "Status": "in_progress", "Note": "handling OAuth"},
		},
		"Findings": []string{"token validated in internal/oauth"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(planText, "Refactor auth") || !strings.Contains(planText, "handling OAuth") {
		t.Fatalf("unexpected plan text: %s", planText)
	}
	gotPlan, err := Dispatch(rt, "s1", "manage_plan", map[string]any{"Action": "get"})
	if err != nil || !strings.Contains(gotPlan, "token validated in internal/oauth") {
		t.Fatalf("unexpected get plan: %q err=%v", gotPlan, err)
	}
	if _, err := Dispatch(rt, "s1", "manage_plan", map[string]any{"Action": "clear"}); err != nil {
		t.Fatal(err)
	}
	cleared, err := Dispatch(rt, "s1", "manage_plan", map[string]any{"Action": "get"})
	if err != nil || !strings.Contains(cleared, `"active":false`) {
		t.Fatalf("expected cleared plan, got %q err=%v", cleared, err)
	}

	// 4. OAuth same-owner sessions share memory and plan across batch reconnects.
	rt.SetClaimOwnerLookup(func(token string) string {
		if token == "good" {
			return "client:gemini"
		}
		return ""
	})
	oa1 := rt.Session("oauth-batch-1", claimOwner(rt, bearerRequest("good"))).ID
	oa2 := rt.Session("oauth-batch-2", claimOwner(rt, bearerRequest("good"))).ID
	other := rt.Session("oauth-other", claimOwner(rt, bearerRequest("other"))).ID

	if _, err := SessionMemory(rt, oa1, SessionMemoryIn{Action: "set", Key: "k", Value: `{"ok":true}`}); err != nil {
		t.Fatal(err)
	}
	sharedMem, err := SessionMemory(rt, oa2, SessionMemoryIn{Action: "get", Key: "k"})
	if err != nil || sharedMem != `{"ok":true}` {
		t.Fatalf("same OAuth owner should share memory, got %q err=%v", sharedMem, err)
	}
	isolatedMem, err := SessionMemory(rt, other, SessionMemoryIn{Action: "get", Key: "k"})
	if err != nil || !strings.Contains(isolatedMem, "not found") {
		t.Fatalf("different OAuth owner should be isolated, got %q err=%v", isolatedMem, err)
	}
	if _, err := ManagePlan(rt, oa1, PlanIn{Action: "set", Goal: "Shared goal"}); err != nil {
		t.Fatal(err)
	}
	sharedPlan, err := ManagePlan(rt, oa2, PlanIn{Action: "get"})
	if err != nil || !strings.Contains(sharedPlan, "Shared goal") {
		t.Fatalf("same OAuth owner should share plan, got %q err=%v", sharedPlan, err)
	}

	// 5. Dispatch session_memory preserves structured non-string Value (dict/list/bool).
	if _, err := Dispatch(rt, "s1", "session_memory", map[string]any{
		"Action": "set",
		"Key":    "obj",
		"Value":  map[string]any{"hits": []any{1, 2}},
	}); err != nil {
		t.Fatal(err)
	}
	gotObj, err := Dispatch(rt, "s1", "session_memory", map[string]any{"Action": "get", "Key": "obj"})
	if err != nil || gotObj != `{"hits":[1,2]}` {
		t.Fatalf("structured session_memory dispatch got %q err=%v", gotObj, err)
	}

	// 6. Concurrent Session(..., owner) updates with SessionMemory and ManagePlan must be race-free.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			sid := "race-session"
			rt.Session(sid, "client:gemini")
			_, _ = SessionMemory(rt, sid, SessionMemoryIn{
				Action: "set",
				Key:    fmt.Sprintf("k%d", idx%4),
				Value:  fmt.Sprintf(`{"n":%d}`, idx),
			})
			_, _ = ManagePlan(rt, sid, PlanIn{
				Action: "set",
				Goal:   "Concurrent check",
				Steps:  []runtime.PlanStep{{Title: "Check", Status: "in_progress"}},
			})
		}()
	}
	wg.Wait()
}
