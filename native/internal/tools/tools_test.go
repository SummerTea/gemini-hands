package tools

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/luckfu/gemini-hands/native/internal/runtime"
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

func bearerRequest(token string) *mcp.CallToolRequest {
	return &mcp.CallToolRequest{
		Extra: &mcp.RequestExtra{
			Header: http.Header{"Authorization": []string{"Bearer " + token}},
		},
	}
}
