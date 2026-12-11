package search

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodeOutlineGoSingleAndDir(t *testing.T) {
	dir := t.TempDir()
	goSrc := `package demo

type Server struct {
	Port int
}

type helper struct{}

func NewServer(port int) *Server {
	return &Server{Port: port}
}

func (s *Server) Start() error {
	return nil
}

func internalInit() {}
`
	goPath := filepath.Join(dir, "server.go")
	if err := os.WriteFile(goPath, []byte(goSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	pySrc := `class Worker:
    def __init__(self, name):
        self.name = name

    def run(self):
        return True

    def _secret(self):
        pass

async def fetch(url):
    return url
`
	if err := os.WriteFile(filepath.Join(dir, "worker.py"), []byte(pySrc), 0o644); err != nil {
		t.Fatal(err)
	}
	mdSrc := "# Title\n```md\n# Not a heading\n```\n## Section\n"
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(mdSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Single file defaults to include_private=true.
	single, err := CodeOutline(goPath, OutlineOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"package demo", "type Server struct", "type helper struct", "func NewServer(port int) *Server", "func (s *Server) Start() error", "func internalInit()"} {
		if !strings.Contains(single, want) {
			t.Fatalf("single outline missing %q:\n%s", want, single)
		}
	}

	// Directory mode defaults to include_private=false.
	dirOut, err := CodeOutline(dir, OutlineOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"server.go", "type Server struct", "func NewServer(port int) *Server", "worker.py", "class Worker", "def __init__(self, name)", "def run(self)", "async def fetch(url)", "README.md", "# Title", "## Section"} {
		if !strings.Contains(dirOut, want) {
			t.Fatalf("dir outline missing %q:\n%s", want, dirOut)
		}
	}
	for _, unwanted := range []string{"type helper struct", "func internalInit()", "def _secret", "Not a heading"} {
		if strings.Contains(dirOut, unwanted) {
			t.Fatalf("dir outline should omit %q:\n%s", unwanted, dirOut)
		}
	}
}

func TestCodeOutlineBOMNestedFenceAndTruncation(t *testing.T) {
	dir := t.TempDir()
	bomPy := append([]byte{0xef, 0xbb, 0xbf}, []byte("def bom_top():\n    return 1\n")...)
	bomPyPath := filepath.Join(dir, "bom.py")
	if err := os.WriteFile(bomPyPath, bomPy, 0o644); err != nil {
		t.Fatal(err)
	}
	pyOut, err := CodeOutline(bomPyPath, OutlineOptions{}, nil)
	if err != nil || !strings.Contains(pyOut, "def bom_top()") {
		t.Fatalf("expected BOM line-1 Python symbol, got %q err=%v", pyOut, err)
	}

	bomMD := append([]byte{0xef, 0xbb, 0xbf}, []byte("# RealTop\n````markdown\n```python\n# InsideNested\n```\n````\n## RealAfter\n")...)
	bomMDPath := filepath.Join(dir, "nested.md")
	if err := os.WriteFile(bomMDPath, bomMD, 0o644); err != nil {
		t.Fatal(err)
	}
	mdOut, err := CodeOutline(bomMDPath, OutlineOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mdOut, "# RealTop") || !strings.Contains(mdOut, "## RealAfter") {
		t.Fatalf("missing markdown headings: %s", mdOut)
	}
	if strings.Contains(mdOut, "InsideNested") {
		t.Fatalf("nested fence leaked heading: %s", mdOut)
	}

	subDir := filepath.Join(dir, "sub")
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(dir, "dirlink")
	if err := os.Symlink(subDir, dirLink); err == nil {
		if _, _, err := outlineSingleFileWithLabel(dirLink, "dirlink", true); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("expected non-regular file error for dirlink in single-file parser, got %v", err)
		}
	}

	// Verify omitted count accounts for totalMatched when both MaxFiles and output size cap hit.
	bigDir := t.TempDir()
	var funcs strings.Builder
	funcs.WriteString("package big\n\n")
	for j := 0; j < 25; j++ {
		fmt.Fprintf(&funcs, "func ExportedHandlerWithLongSignatureName%02d(argOne string, argTwo int) error { return nil }\n", j)
	}
	for i := 0; i < 65; i++ {
		name := filepath.Join(bigDir, fmt.Sprintf("f_%03d.go", i))
		if err := os.WriteFile(name, []byte(funcs.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bigOut, err := CodeOutline(bigDir, OutlineOptions{MaxFiles: 55}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(bigOut, "65 files matched, showing up to 55") || !strings.Contains(bigOut, "more files omitted due to output size limit") {
		t.Fatalf("unexpected big directory outline header/footer:\n%s", bigOut)
	}
	// Ensure more than 10 (65 - 55) files are counted when size limit stops before index 55.
	if strings.Contains(bigOut, "... 10 more files omitted due to output size limit") {
		t.Fatalf("omitted count did not include remaining files past MaxFiles:\n%s", bigOut)
	}
}
