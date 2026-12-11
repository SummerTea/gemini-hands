package tools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/luckfu/gemini-hands/internal/runtime"
	"github.com/luckfu/gemini-hands/internal/search"
)

// OutlineIn is the input for code_outline.
type OutlineIn struct {
	Path           string `json:"Path"`
	MaxDepth       *int   `json:"MaxDepth,omitempty"`
	MaxFiles       *int   `json:"MaxFiles,omitempty"`
	IncludePrivate *bool  `json:"IncludePrivate,omitempty"`
}

func mountOutlineTool(server *mcp.Server, rt *runtime.Runtime) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "code_outline",
		Description: "Return a compact structural outline (types, functions, methods, classes, headings, and line ranges) for a file or directory inside the workspace without reading entire files. Prefer this before bulk read_file calls when exploring a codebase.",
		Annotations: readOnlyHints("Code Outline"),
		InputSchema: schema([]string{"Path"},
			prop{"Path", "string", "Absolute file or directory path inside the workspace."},
			prop{"MaxDepth", "integer", "Maximum directory depth when Path is a directory (default 4, max 10)."},
			prop{"MaxFiles", "integer", "Maximum number of files to summarize for a directory (default 80, max 300)."},
			prop{"IncludePrivate", "boolean", "Include unexported/private symbols. Defaults to true for a single file and false for a directory."},
		),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in OutlineIn) (*mcp.CallToolResult, any, error) {
		sid := bindSession(rt, req)
		text, err := CodeOutline(rt, in)
		if err != nil {
			recordCall(rt, sid, "code_outline", in, "", err)
			return nil, nil, err
		}
		return textResultRecorded(rt, sid, "", "code_outline", in, text), nil, nil
	})
}

// CodeOutline extracts a compact structural outline inside the workspace.
func CodeOutline(rt *runtime.Runtime, in OutlineIn) (string, error) {
	path, err := allowed(rt, in.Path)
	if err != nil {
		return "", err
	}
	opt := search.OutlineOptions{
		IncludePrivate: in.IncludePrivate,
	}
	if in.MaxDepth != nil {
		opt.MaxDepth = *in.MaxDepth
	}
	if in.MaxFiles != nil {
		opt.MaxFiles = *in.MaxFiles
	}
	text, err := search.CodeOutline(path, opt, rt.Allowed)
	if err != nil {
		return "", wrapOS("code_outline", err)
	}
	return text, nil
}
