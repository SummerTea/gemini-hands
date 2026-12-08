// Package skills builds the compact workspace index included in MCP instructions.
//
// It scans only <workspace>/AGENTS.md, <workspace>/CLAUDE.md, and
// <workspace>/.agents/skills/*/SKILL.md. Frontmatter name and description are
// sanitized because those files are untrusted. File bodies are never copied
// into the index.
package skills

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/luckfu/gemini-hands/native/internal/guard"
	"github.com/luckfu/gemini-hands/native/internal/runtime"
)

const (
	// MaxSkills is the most skills kept in the index.
	MaxSkills = 200
	// InstructionBudget is the UTF-8 byte cap for the whole initialize text.
	InstructionBudget = 8192
	// MaxConventionContentBytes is the UTF-8 byte cap per inlined convention file.
	MaxConventionContentBytes = 16 * 1024
	maxSkillsJSONBytes        = 56 * 1024
	maxContextJSONBytes       = maxSkillsJSONBytes
	nameLimit                 = 64
	descriptionLimit          = 160
	frontmatterBytes          = 8192
	noDescription             = "(no description)"
	binaryConventionNote      = "Binary file. It was not inlined."
)

var (
	errSkip = errors.New("skip")
	ansi    = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

	cacheMu sync.Mutex
	cache   = map[string]Index{}
)

// Convention is one project convention file at the workspace root.
type Convention struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// ConventionContext is one live project convention file with inlined contents.
type ConventionContext struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
}

// Skill is one indexed SKILL.md, without its body.
type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
}

// Index is the cached capability list for one workspace.
type Index struct {
	Workspace   string       `json:"workspace"`
	Conventions []Convention `json:"conventions"`
	Skills      []Skill      `json:"skills"`
	Omitted     int          `json:"omitted"`
	stamp       string
}

// WorkspaceContext is the live capability and inlined convention payload for workspace_context.
type WorkspaceContext struct {
	Workspace   string              `json:"workspace"`
	Conventions []ConventionContext `json:"conventions"`
	Skills      []Skill             `json:"skills"`
	Omitted     int                 `json:"omitted"`
}

// JSON encodes the index without HTML escaping and without the cache stamp,
// keeping the payload within maxSkillsJSONBytes by moving trailing entries into Omitted.
func (idx Index) JSON() (string, error) {
	return idx.jsonWithin(maxSkillsJSONBytes)
}

func (idx Index) jsonWithin(limit int) (string, error) {
	out, _, err := fitSkills(idx.Skills, idx.Omitted, func(skills []Skill, omitted int) (string, error) {
		trimmed := idx
		trimmed.Skills = skills
		trimmed.Omitted = omitted
		return encodeJSON(trimmed)
	}, limit)
	return out, err
}

// JSON encodes the live workspace context within maxContextJSONBytes.
func (ctx WorkspaceContext) JSON() (string, error) {
	return ctx.jsonWithin(maxContextJSONBytes)
}

func (ctx WorkspaceContext) jsonWithin(limit int) (string, error) {
	conventions := ctx.Conventions
	if conventions == nil {
		conventions = []ConventionContext{}
	}
	skills := ctx.Skills
	if skills == nil {
		skills = []Skill{}
	}
	out, fits, err := fitSkills(skills, ctx.Omitted, func(sub []Skill, omitted int) (string, error) {
		return encodeJSON(WorkspaceContext{
			Workspace:   ctx.Workspace,
			Conventions: conventions,
			Skills:      sub,
			Omitted:     omitted,
		})
	}, limit)
	if err != nil || fits || len(conventions) == 0 {
		return out, err
	}

	droppedOmitted := ctx.Omitted + len(skills)
	hi := 0
	for _, item := range conventions {
		if len(item.Content) > hi {
			hi = len(item.Content)
		}
	}
	lo := 0
	best := ""
	for lo <= hi {
		mid := lo + (hi-lo)/2
		cand, cErr := encodeJSON(WorkspaceContext{
			Workspace:   ctx.Workspace,
			Conventions: capConventions(conventions, mid),
			Skills:      []Skill{},
			Omitted:     droppedOmitted,
		})
		if cErr != nil {
			return "", cErr
		}
		if len(cand) <= limit {
			best = cand
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	if best != "" {
		return best, nil
	}
	return encodeJSON(WorkspaceContext{
		Workspace:   ctx.Workspace,
		Conventions: capConventions(conventions, 0),
		Skills:      []Skill{},
		Omitted:     droppedOmitted,
	})
}

func fitSkills(skills []Skill, omitted int, encodeFn func([]Skill, int) (string, error), limit int) (string, bool, error) {
	out, err := encodeFn(skills, omitted)
	if err != nil {
		return "", false, err
	}
	if len(out) <= limit {
		return out, true, nil
	}
	if len(skills) == 0 {
		return out, false, nil
	}
	lo, hi := 0, len(skills)
	best := ""
	for lo <= hi {
		mid := lo + (hi-lo)/2
		cand, cErr := encodeFn(skills[:mid], omitted+(len(skills)-mid))
		if cErr != nil {
			return "", false, cErr
		}
		if len(cand) <= limit {
			best = cand
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	if best != "" {
		return best, true, nil
	}
	fallback, fErr := encodeFn([]Skill{}, omitted+len(skills))
	if fErr != nil {
		return "", false, fErr
	}
	return fallback, len(fallback) <= limit, nil
}

func capConventions(conventions []ConventionContext, capBytes int) []ConventionContext {
	out := make([]ConventionContext, len(conventions))
	for i, item := range conventions {
		if len(item.Content) <= capBytes {
			out[i] = item
			continue
		}
		out[i] = ConventionContext{
			Name:      item.Name,
			Path:      item.Path,
			Content:   string(trimUTF8([]byte(item.Content), capBytes)),
			Truncated: true,
		}
	}
	return out
}

func encodeJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

// Load returns the cached index, rebuilding it when a convention file or
// SKILL.md mtime changes. Callers other than instructions and list_skills
// should not use this.
func Load(root string) Index {
	root = runtime.Canonical(root)
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if found, ok := cache[root]; ok && found.stamp == stamp(root) {
		return found
	}
	fresh := scan(root)
	cache[root] = fresh
	return fresh
}

// LoadContext returns the live workspace context with inlined AGENTS.md/CLAUDE.md bodies and the up-to-date skills index.
func LoadContext(root string) WorkspaceContext {
	root = runtime.Canonical(root)
	idx := Load(root)
	conventions := make([]ConventionContext, 0, len(idx.Conventions))
	for _, item := range idx.Conventions {
		content, truncated, ok := readConventionBody(root, item.Path, MaxConventionContentBytes)
		if !ok {
			continue
		}
		conventions = append(conventions, ConventionContext{
			Name:      item.Name,
			Path:      item.Path,
			Content:   content,
			Truncated: truncated,
		})
	}
	skillsCopy := make([]Skill, len(idx.Skills))
	copy(skillsCopy, idx.Skills)
	return WorkspaceContext{
		Workspace:   idx.Workspace,
		Conventions: conventions,
		Skills:      skillsCopy,
		Omitted:     idx.Omitted,
	}
}

// Render appends the index to static. The workspace root and convention files
// stay ahead of skills. budget is a UTF-8 byte cap for the whole string.
func Render(static, workspace string, index Index) string {
	return render(static, workspace, index, InstructionBudget)
}

func render(static, workspace string, index Index, budget int) string {
	var chunks []string
	chunks = append(chunks, static, "Workspace root: "+workspace+"\n")
	if len(index.Conventions) > 0 {
		chunks = append(chunks, "\n")
		for _, item := range index.Conventions {
			chunks = append(chunks, item.Name+": "+item.Path+" — project convention; read this file before acting.\n")
		}
	}
	base := strings.Join(chunks, "")
	if len(index.Skills) == 0 && index.Omitted == 0 {
		return base
	}
	header := "\nSkills:\n"
	lines := make([]string, len(index.Skills))
	for i, item := range index.Skills {
		lines[i] = item.Name + " — " + item.Description + " — " + item.Path + "\n"
	}
	prefix := base + header
	fits := func(text string) bool { return len(text) <= budget }
	var shown []string
	for i, line := range lines {
		rest := len(lines) - i - 1 + index.Omitted
		tail := ""
		if rest > 0 {
			tail = overflow(rest)
		}
		if fits(prefix + strings.Join(shown, "") + line + tail) {
			shown = append(shown, line)
			continue
		}
		note := overflow(len(lines) - i + index.Omitted)
		if fits(prefix + strings.Join(shown, "") + note) {
			return prefix + strings.Join(shown, "") + note
		}
		if fits(base + strings.Join(shown, "") + note) {
			return base + strings.Join(shown, "") + note
		}
		if fits(base + note) {
			return base + note
		}
		return base
	}
	if index.Omitted > 0 {
		note := overflow(index.Omitted)
		if fits(prefix + strings.Join(shown, "") + note) {
			return prefix + strings.Join(shown, "") + note
		}
		if fits(base + strings.Join(shown, "") + note) {
			return base + strings.Join(shown, "") + note
		}
		if fits(base + note) {
			return base + note
		}
		return base
	}
	return prefix + strings.Join(shown, "")
}

func overflow(count int) string {
	return fmt.Sprintf("… and %d more skills, call list_skills\n", count)
}

func scan(root string) Index {
	conventions := make([]Convention, 0)
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if item, ok := convention(filepath.Join(root, name), name, root); ok {
			conventions = append(conventions, item)
		}
	}
	skills, omitted := collectSkills(root)
	if skills == nil {
		skills = []Skill{}
	}
	return Index{
		Workspace:   root,
		Conventions: conventions,
		Skills:      skills,
		Omitted:     omitted,
		stamp:       stamp(root),
	}
}

func convention(path, name, root string) (Convention, bool) {
	allowed, err := allow(root, path)
	if err != nil || !isRegular(allowed) || !singleLine(allowed) {
		return Convention{}, false
	}
	return Convention{Name: name, Path: allowed}, true
}

func collectSkills(root string) ([]Skill, int) {
	skillsDir := filepath.Join(root, ".agents", "skills")
	allowedDir, err := allow(root, skillsDir)
	if err != nil {
		return []Skill{}, 0
	}
	info, err := os.Stat(allowedDir)
	if err != nil || !info.IsDir() {
		return []Skill{}, 0
	}
	entries, err := os.ReadDir(allowedDir)
	if err != nil {
		return []Skill{}, 0
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	found := make([]Skill, 0)
	for _, entry := range entries {
		child, err := allow(root, filepath.Join(allowedDir, entry.Name()))
		if err != nil {
			continue
		}
		childInfo, err := os.Stat(child)
		if err != nil || !childInfo.IsDir() {
			continue
		}
		skillPath, err := allow(root, filepath.Join(child, "SKILL.md"))
		if err != nil || !isRegular(skillPath) || !singleLine(skillPath) {
			continue
		}
		text, err := readHead(skillPath)
		rawName, rawDescription := "", ""
		if err == nil {
			if meta := parseFrontmatter(text); meta != nil {
				rawName = meta["name"]
				rawDescription = meta["description"]
			}
		}
		skillName := sanitizeField(rawName, nameLimit)
		if skillName == "" {
			skillName = sanitizeField(entry.Name(), nameLimit)
		}
		if skillName == "" || !singleLine(skillName) {
			continue
		}
		description := sanitizeField(rawDescription, descriptionLimit)
		if description == "" {
			description = noDescription
		}
		found = append(found, Skill{Name: skillName, Description: description, Path: skillPath})
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].Name < found[j].Name })
	omitted := 0
	if len(found) > MaxSkills {
		omitted = len(found) - MaxSkills
		found = found[:MaxSkills]
	}
	return found, omitted
}

func stamp(root string) string {
	var b strings.Builder
	writeSig(&b, filepath.Join(root, "AGENTS.md"))
	writeSig(&b, filepath.Join(root, "CLAUDE.md"))
	skillsDir := filepath.Join(root, ".agents", "skills")
	writeSig(&b, skillsDir)
	allowed, err := allow(root, skillsDir)
	if err != nil {
		return b.String()
	}
	info, err := os.Stat(allowed)
	if err != nil || !info.IsDir() {
		return b.String()
	}
	entries, err := os.ReadDir(allowed)
	if err != nil {
		return b.String()
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		b.WriteString(entry.Name())
		b.WriteByte(0)
		writeSig(&b, filepath.Join(allowed, entry.Name(), "SKILL.md"))
	}
	return b.String()
}

func writeSig(b *strings.Builder, path string) {
	info, err := os.Lstat(path)
	if err != nil {
		b.WriteString("missing\n")
		return
	}
	fmt.Fprintf(b, "%d %d %d", info.Mode()&os.ModeType, info.ModTime().UnixNano(), info.Size())
	if info.Mode()&os.ModeSymlink != 0 {
		if target, statErr := os.Stat(path); statErr == nil {
			fmt.Fprintf(b, " -> %d %d", target.ModTime().UnixNano(), target.Size())
		}
	}
	b.WriteByte('\n')
}

func allow(root, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errSkip
	}
	cleaned := runtime.Canonical(raw)
	if guard.IsSensitive(cleaned) || guard.IsSensitive(raw) {
		return "", errSkip
	}
	canonRoot := runtime.Canonical(root)
	if cleaned != canonRoot && !runtime.Within(cleaned, canonRoot) {
		return "", errSkip
	}
	return cleaned, nil
}

func isRegular(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return info.Mode().IsRegular()
}

func readConventionBody(root, rawPath string, limit int) (string, bool, bool) {
	allowed, err := allow(root, rawPath)
	if err != nil || !isRegular(allowed) {
		return "", false, false
	}
	file, err := os.Open(allowed)
	if err != nil {
		return "", false, false
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return "", false, false
	}
	head := raw
	if len(head) > 8192 {
		head = head[:8192]
	}
	if bytes.IndexByte(head, 0) >= 0 {
		return binaryConventionNote, true, true
	}
	truncated := len(raw) > limit
	if truncated {
		raw = trimUTF8(raw, limit)
	}
	return strings.ToValidUTF8(string(raw), "\uFFFD"), truncated, true
}

func trimUTF8(data []byte, limit int) []byte {
	if limit <= 0 {
		return nil
	}
	if limit > len(data) {
		limit = len(data)
	}
	raw := data[:limit]
	i := len(raw)
	for i > 0 && raw[i-1]&0xC0 == 0x80 {
		i--
	}
	if i > 0 {
		lead := raw[i-1]
		if lead >= 0xC0 {
			expected := 2
			if lead >= 0xE0 {
				expected = 3
			}
			if lead >= 0xF0 {
				expected = 4
			}
			if len(raw)-(i-1) < expected {
				return raw[:i-1]
			}
		}
	}
	return raw
}

func readHead(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	buf := make([]byte, frontmatterBytes)
	n, err := file.Read(buf)
	if err != nil && err != io.EOF {
		return "", err
	}
	return string(buf[:n]), nil
}

func singleLine(text string) bool {
	return !strings.ContainsAny(text, "\n\r\x00")
}

func sanitizeField(text string, limit int) string {
	text = ansi.ReplaceAllString(text, "")
	var b strings.Builder
	for _, r := range text {
		switch r {
		case '\n', '\r', '\t':
			b.WriteByte(' ')
		case '—', '–':
			b.WriteByte('-')
		default:
			if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Cs, unicode.Co, unicode.Cn) {
				continue
			}
			b.WriteRune(r)
		}
	}
	collapsed := strings.Join(strings.Fields(b.String()), " ")
	runes := []rune(collapsed)
	if len(runes) <= limit {
		return collapsed
	}
	return strings.TrimRightFunc(string(runes[:limit-1]), unicode.IsSpace) + "…"
}

func parseFrontmatter(text string) map[string]string {
	text = strings.TrimPrefix(text, "\uFEFF")
	lines := splitLines(text)
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return nil
	}
	data := map[string]string{}
	index := 1
	for index < len(lines) {
		line := lines[index]
		if strings.TrimSpace(line) == "---" {
			return data
		}
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimLeft(line, " \t"), "#") || (len(line) > 0 && (line[0] == ' ' || line[0] == '\t')) || !strings.Contains(line, ":") {
			index++
			continue
		}
		key, raw, _ := strings.Cut(line, ":")
		key = strings.TrimSpace(key)
		value, next := takeValue(lines, index, strings.TrimSpace(raw))
		index = next
		if key != "" {
			if _, exists := data[key]; !exists {
				data[key] = value
			}
		}
	}
	return nil
}

func takeValue(lines []string, index int, raw string) (string, int) {
	switch raw {
	case ">", ">-", ">+", "|", "|-", "|+":
		return block(lines, index+1)
	}
	if raw == "" && index+1 < len(lines) {
		next := lines[index+1]
		if next != "" && (next[0] == ' ' || next[0] == '\t') {
			return block(lines, index+1)
		}
	}
	return unquote(raw), index + 1
}

func block(lines []string, index int) (string, int) {
	parts := []string{}
	for index < len(lines) {
		line := lines[index]
		if strings.TrimSpace(line) == "---" {
			break
		}
		if strings.TrimSpace(line) != "" && (line[0] != ' ' && line[0] != '\t') {
			break
		}
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			parts = append(parts, trimmed)
		}
		index++
	}
	return strings.Join(parts, " "), index
}

func unquote(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if raw[0] == '"' || raw[0] == '\'' {
		quote := raw[0]
		var out strings.Builder
		escaped := false
		for i := 1; i < len(raw); i++ {
			char := raw[i]
			if escaped {
				if quote == '"' && (char == 'n' || char == 't') {
					out.WriteByte(' ')
				} else if char == quote || char == '\\' {
					out.WriteByte(char)
				} else {
					out.WriteByte(char)
				}
				escaped = false
				continue
			}
			if char == '\\' && quote == '"' {
				escaped = true
				continue
			}
			if char == quote {
				return out.String()
			}
			out.WriteByte(char)
		}
		return out.String()
	}
	if before, _, ok := strings.Cut(raw, " #"); ok {
		return strings.TrimRight(before, " \t")
	}
	return raw
}

func splitLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
