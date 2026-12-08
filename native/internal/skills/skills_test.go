package skills

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/luckfu/gemini-hands/native/internal/runtime"
)

func canonicalTempDir(t *testing.T) string {
	t.Helper()
	return runtime.Canonical(t.TempDir())
}

func TestAbsentFilesKeepOnlyTheWorkspaceRoot(t *testing.T) {
	root := canonicalTempDir(t)
	index := Load(root)
	text := Render("GUIDE\n", root, index)
	if !strings.HasPrefix(text, "GUIDE\n") || !strings.HasSuffix(text, "Workspace root: "+root+"\n") {
		t.Fatalf("text: %q", text)
	}
	if strings.Contains(text, "project convention") || strings.Contains(text, "Skills:") || strings.Contains(text, "list_skills") {
		t.Fatalf("empty workspace invented an index: %s", text)
	}
	payload := decode(t, index)
	if payload["workspace"] != root || len(skillsOf(t, payload)) != 0 || payload["omitted"].(float64) != 0 {
		t.Fatalf("payload %#v", payload)
	}
}

func TestConventionsAndSkillsOmitBodies(t *testing.T) {
	root := canonicalTempDir(t)
	writeFile(t, filepath.Join(root, "AGENTS.md"), "# agents\nSECRET_AGENTS_BODY\n")
	writeFile(t, filepath.Join(root, "CLAUDE.md"), "# claude\nSECRET_CLAUDE_BODY\n")
	writeSkill(t, root, "demo", "---\nname: demo\ndescription: Demo skill\n---\nSECRET_SKILL_BODY\n")
	index := Load(root)
	text := Render("GUIDE\n", root, index)
	agents := "AGENTS.md: " + filepath.Join(root, "AGENTS.md") + " — project convention; read this file before acting."
	claude := "CLAUDE.md: " + filepath.Join(root, "CLAUDE.md") + " — project convention; read this file before acting."
	if !strings.Contains(text, "Workspace root: "+root) || !strings.Contains(text, agents) || !strings.Contains(text, claude) {
		t.Fatalf("missing convention lines: %s", text)
	}
	if strings.Index(text, "Workspace root:") > strings.Index(text, agents) || strings.Index(text, agents) > strings.Index(text, claude) {
		t.Fatalf("order: %s", text)
	}
	if !strings.Contains(text, "demo — Demo skill —") || !strings.Contains(text, filepath.Join(root, ".agents", "skills", "demo", "SKILL.md")) {
		t.Fatalf("skill line: %s", text)
	}
	for _, marker := range []string{"SECRET_AGENTS_BODY", "SECRET_CLAUDE_BODY", "SECRET_SKILL_BODY"} {
		if strings.Contains(text, marker) {
			t.Fatalf("body leaked: %s", marker)
		}
	}
	if strings.Count(text, "Workspace root:") != 1 {
		t.Fatalf("workspace repeated: %s", text)
	}
}

func TestOnlyAgentsSkillsIsScanned(t *testing.T) {
	root := canonicalTempDir(t)
	writeSkill(t, root, "visible", "---\nname: visible\ndescription: shown\n---\nVISIBLE_BODY\n")
	writeFile(t, filepath.Join(root, ".claude", "skills", "hidden", "SKILL.md"), "---\nname: claude-skill\ndescription: hidden\n---\n")
	writeFile(t, filepath.Join(root, ".opencode", "skills", "hidden", "SKILL.md"), "---\nname: opencode-skill\ndescription: hidden\n---\n")
	writeFile(t, filepath.Join(root, "skills", "hidden", "SKILL.md"), "---\nname: root-skill\ndescription: hidden\n---\n")
	writeFile(t, filepath.Join(root, ".agents", "skills", "visible", "nested", "SKILL.md"), "---\nname: nested-skill\ndescription: hidden\n---\n")
	writeFile(t, filepath.Join(root, ".agents", "skills", "SKILL.md"), "---\nname: too-high\ndescription: hidden\n---\n")
	writeFile(t, filepath.Join(root, ".agents", "skills", "notes", "README.md"), "---\nname: notes\ndescription: hidden\n---\n")
	text, payload := indexed(t, root)
	if !strings.Contains(text, "visible — shown —") {
		t.Fatalf("visible skill missing: %s", text)
	}
	blob := mustJSON(t, payload)
	for _, hidden := range []string{"claude-skill", "opencode-skill", "root-skill", "nested-skill", "too-high", "notes"} {
		if strings.Contains(text, hidden) || strings.Contains(blob, hidden) {
			t.Fatalf("indexed %s\n%s", hidden, text)
		}
	}
	if names := skillNames(t, payload); len(names) != 1 || names[0] != "visible" {
		t.Fatalf("names %#v", names)
	}
}

func TestFrontmatterSanitizationAndStableNameOrder(t *testing.T) {
	root := canonicalTempDir(t)
	dirty := "---\nname: \"bad\x00name\x1b[2m\"\ndescription: >\n  hello\n  world — injected\n---\nBODY_MARKER_9f3a\n"
	writeSkill(t, root, "dirty", dirty)
	writeSkill(t, root, "long", "---\nname: "+strings.Repeat("n", 80)+"\ndescription: "+strings.Repeat("d", 200)+"\n---\nLONG_BODY\n")
	writeSkill(t, root, "plain", "plain skill\nPLAIN_BODY\n")
	writeSkill(t, root, "b-dir", "---\nname: same\ndescription: second\n---\n")
	writeSkill(t, root, "a-dir", "---\nname: same\ndescription: first\n---\n")
	text, payload := indexed(t, root)
	byDir := map[string]map[string]any{}
	for _, item := range skillsOf(t, payload) {
		byDir[filepath.Base(filepath.Dir(item["path"].(string)))] = item
	}
	if byDir["dirty"]["name"] != "badname" || byDir["dirty"]["description"] != "hello world - injected" {
		t.Fatalf("dirty %#v", byDir["dirty"])
	}
	if byDir["long"]["name"] != strings.Repeat("n", 63)+"…" || byDir["long"]["description"] != strings.Repeat("d", 159)+"…" {
		t.Fatalf("long %#v", byDir["long"])
	}
	if byDir["plain"]["name"] != "plain" || byDir["plain"]["description"] != "(no description)" {
		t.Fatalf("plain %#v", byDir["plain"])
	}
	var same []string
	for _, item := range skillsOf(t, payload) {
		if item["description"] == "first" || item["description"] == "second" {
			same = append(same, filepath.Base(filepath.Dir(item["path"].(string))))
		}
	}
	if len(same) != 2 || same[0] != "a-dir" || same[1] != "b-dir" {
		t.Fatalf("order %#v", same)
	}
	blob := mustJSON(t, payload)
	for _, marker := range []string{"BODY_MARKER_9f3a", "LONG_BODY", "PLAIN_BODY", "\x00", "\x1b"} {
		if strings.Contains(text, marker) || strings.Contains(blob, marker) {
			t.Fatalf("leaked %q", marker)
		}
	}
}

func TestSymlinkEscapesAndSensitivePathsAreSkipped(t *testing.T) {
	parent := canonicalTempDir(t)
	root := filepath.Join(parent, "ws")
	if err := os.MkdirAll(filepath.Join(root, ".agents", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(parent, "outside")
	writeFile(t, filepath.Join(outside, "SKILL.md"), "---\nname: leaked\ndescription: no\n---\nLEAKED_BODY\n")
	if err := os.Symlink(outside, filepath.Join(root, ".agents", "skills", "evil")); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(root, ".agents", "skills", "linked-file")
	if err := os.Mkdir(linkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "SKILL.md"), filepath.Join(linkDir, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, root, "good", "---\nname: good\ndescription: ok\n---\n")
	secret := filepath.Join(root, ".agents", "skills", "creds")
	writeFile(t, filepath.Join(secret, "SKILL.md"), "---\nname: creds\ndescription: token\n---\nTOKEN_BODY\n")
	t.Setenv("GEMINI_HANDS_HOME", secret)
	text, payload := indexed(t, root)
	blob := mustJSON(t, payload)
	if !strings.Contains(text, "good — ok —") {
		t.Fatalf("good skill missing: %s", text)
	}
	for _, hidden := range []string{"leaked", "creds", "LEAKED_BODY", "TOKEN_BODY"} {
		if strings.Contains(text, hidden) || strings.Contains(blob, hidden) {
			t.Fatalf("indexed %s\n%s", hidden, text)
		}
	}
	if names := skillNames(t, payload); len(names) != 1 || names[0] != "good" {
		t.Fatalf("names %#v", names)
	}

	escaped := filepath.Join(parent, "escaped")
	outsideRoot := filepath.Join(parent, "outside-skills", "evil")
	writeFile(t, filepath.Join(outsideRoot, "SKILL.md"), "---\nname: leaked-root\ndescription: no\n---\nLEAKED_ROOT\n")
	if err := os.MkdirAll(filepath.Join(escaped, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outsideRoot), filepath.Join(escaped, ".agents", "skills")); err != nil {
		t.Fatal(err)
	}
	escapedText, escapedPayload := indexed(t, escaped)
	if strings.Contains(escapedText, "leaked-root") || strings.Contains(escapedText, "Skills:") {
		t.Fatalf("escaped skills dir was indexed: %s", escapedText)
	}
	if len(skillsOf(t, escapedPayload)) != 0 || !strings.Contains(escapedText, "Workspace root: "+escaped) {
		t.Fatalf("escaped payload %#v text %s", escapedPayload, escapedText)
	}
}

func TestBudgetOverflowKeepsThePrefix(t *testing.T) {
	empty := Index{
		Workspace:   "/work",
		Conventions: []Convention{{Name: "AGENTS.md", Path: "/work/AGENTS.md"}},
		Skills:      []Skill{},
	}
	prefix := render("GUIDE\n", "/work", empty, 1_000_000)
	index := empty
	index.Skills = make([]Skill, 5)
	for i := range index.Skills {
		index.Skills[i] = Skill{Name: "s" + string(rune('0'+i)), Description: strings.Repeat("d", 40), Path: "/work/s" + string(rune('0'+i)) + ".md"}
	}
	wide := render("GUIDE\n", "/work", index, 1_000_000)
	if strings.Contains(wide, "more skills") || strings.Index(wide, "Workspace root:") > strings.Index(wide, "AGENTS.md:") || strings.Index(wide, "AGENTS.md:") > strings.Index(wide, "s0 —") {
		t.Fatalf("wide: %s", wide)
	}
	header := "\nSkills:\n"
	note := "… and 5 more skills, call list_skills\n"
	tight := render("GUIDE\n", "/work", index, len(prefix+header+note))
	if !strings.Contains(tight, "Workspace root: /work") || !strings.Contains(tight, "AGENTS.md: /work/AGENTS.md — project convention; read this file before acting.") {
		t.Fatalf("tight prefix: %s", tight)
	}
	if !strings.Contains(tight, strings.TrimRight(note, "\n")) || strings.Contains(tight, "s0 —") || len(tight) > len(prefix+header+note) {
		t.Fatalf("tight: %s", tight)
	}
	first := "s0 — " + strings.Repeat("d", 40) + " — /work/s0.md\n"
	oneNote := "… and 4 more skills, call list_skills\n"
	one := render("GUIDE\n", "/work", index, len(prefix+header+first+oneNote))
	if !strings.Contains(one, "s0 —") || strings.Contains(one, "s1 —") || !strings.Contains(one, strings.TrimRight(oneNote, "\n")) {
		t.Fatalf("one: %s", one)
	}
}

func TestRealBudgetOverflowAndListSkills(t *testing.T) {
	root := canonicalTempDir(t)
	writeFile(t, filepath.Join(root, "AGENTS.md"), "agents\n")
	for number := 0; number < 40; number++ {
		name := "skill-" + pad(number)
		writeSkill(t, root, name, "---\nname: "+name+"\ndescription: "+strings.Repeat("d", 160)+"\n---\nBODY\n")
	}
	index := Load(root)
	text := Render(guideSized(), root, index)
	if len(text) > InstructionBudget {
		t.Fatalf("budget %d", len(text))
	}
	if !strings.Contains(text, "Workspace root: "+root) || !strings.Contains(text, "AGENTS.md:") || !strings.Contains(text, "skill-000 —") || strings.Contains(text, "skill-039 —") {
		t.Fatalf("text: %s", text)
	}
	if !strings.Contains(text, "more skills, call list_skills") || strings.Index(text, "Workspace root:") > strings.Index(text, "AGENTS.md:") || strings.Index(text, "AGENTS.md:") > strings.Index(text, "Skills:") {
		t.Fatalf("order: %s", text)
	}
	payload := decode(t, index)
	skills := skillsOf(t, payload)
	if len(skills) != 40 || skills[0]["name"] != "skill-000" || skills[len(skills)-1]["name"] != "skill-039" || payload["omitted"].(float64) != 0 {
		t.Fatalf("payload skills %d %#v", len(skills), payload["omitted"])
	}
	if strings.Contains(text, "BODY") {
		t.Fatal("body leaked into instructions")
	}
}

func TestIndexCapIs200(t *testing.T) {
	root := canonicalTempDir(t)
	for number := 0; number < 205; number++ {
		name := "skill-" + pad(number)
		writeSkill(t, root, name, "---\nname: "+name+"\ndescription: x\n---\n")
	}
	index := Load(root)
	text := Render("GUIDE\n", root, index)
	if len(text) > InstructionBudget {
		t.Fatalf("budget %d", len(text))
	}
	payload := decode(t, index)
	skills := skillsOf(t, payload)
	if len(skills) != 200 || payload["omitted"].(float64) != 5 {
		t.Fatalf("len %d omitted %#v", len(skills), payload["omitted"])
	}
	if skills[0]["name"] != "skill-000" || skills[len(skills)-1]["name"] != "skill-199" {
		t.Fatalf("range %s .. %s", skills[0]["name"], skills[len(skills)-1]["name"])
	}
	blob := mustJSON(t, payload)
	if strings.Contains(blob, "skill-200") || strings.Contains(text, "skill-204") || !strings.Contains(text, "Workspace root: "+root) {
		t.Fatalf("cap leak text %s", text)
	}
}

func TestCacheIsReusedUntilMtimeChanges(t *testing.T) {
	root := canonicalTempDir(t)
	path := writeSkill(t, root, "demo", "---\nname: demo\ndescription: Demo skill\n---\n")
	first := Load(root)
	second := Load(root)
	if len(first.Skills) != 1 || &first.Skills[0] != &second.Skills[0] {
		t.Fatal("expected the cached skill slice")
	}
	writeFile(t, path, "---\nname: demo\ndescription: Changed skill\n---\n")
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	third := Load(root)
	if third.Skills[0].Description != "Changed skill" {
		t.Fatalf("description %q", third.Skills[0].Description)
	}
	if &third.Skills[0] == &first.Skills[0] {
		t.Fatal("mtime change should rebuild the index")
	}
}

func TestRenderMatchesPythonBudgetShape(t *testing.T) {
	index := Index{
		Workspace:   "/work",
		Conventions: []Convention{},
		Skills:      []Skill{},
	}
	text := render("GUIDE\n", "/work", index, InstructionBudget)
	if text != "GUIDE\nWorkspace root: /work\n" {
		t.Fatalf("%q", text)
	}
}

func TestRenderIncludesOmittedCount(t *testing.T) {
	index := Index{
		Workspace: "/work",
		Omitted:   5,
		Skills: []Skill{
			{Name: "s0", Description: "desc0", Path: "/work/s0.md"},
			{Name: "s1", Description: "desc1", Path: "/work/s1.md"},
			{Name: "s2", Description: "desc2", Path: "/work/s2.md"},
		},
	}
	wide := render("GUIDE\n", "/work", index, 10000)
	if !strings.Contains(wide, "… and 5 more skills, call list_skills") {
		t.Fatalf("expected omitted count in wide render: %s", wide)
	}
	prefix := "GUIDE\nWorkspace root: /work\n\nSkills:\n"
	first := "s0 — desc0 — /work/s0.md\n"
	note := "… and 7 more skills, call list_skills\n"
	tight := render("GUIDE\n", "/work", index, len(prefix+first+note))
	if !strings.Contains(tight, "s0 —") || strings.Contains(tight, "s1 —") || !strings.Contains(tight, strings.TrimRight(note, "\n")) {
		t.Fatalf("expected omitted + truncated count (7): %s", tight)
	}
}

func TestJSONRespectsByteBudget(t *testing.T) {
	items := make([]Skill, MaxSkills)
	longDesc := strings.Repeat("中", 160) // 480 bytes UTF-8
	for i := range items {
		items[i] = Skill{
			Name:        "skill-" + pad(i),
			Description: longDesc,
			Path:        "/workspace/.agents/skills/skill-" + pad(i) + "/SKILL.md",
		}
	}
	index := Index{
		Workspace: "/workspace",
		Skills:    items,
	}
	raw, err := index.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > maxSkillsJSONBytes {
		t.Fatalf("JSON exceeded byte budget: %d > %d", len(raw), maxSkillsJSONBytes)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	gotSkills := skillsOf(t, payload)
	omitted := int(payload["omitted"].(float64))
	if len(gotSkills) == 0 || len(gotSkills) >= MaxSkills {
		t.Fatalf("expected trimmed skills within budget, got %d", len(gotSkills))
	}
	if omitted != MaxSkills-len(gotSkills) {
		t.Fatalf("omitted=%d, want %d", omitted, MaxSkills-len(gotSkills))
	}
}

func TestWorkspaceContextEmptyLiveReloadAndSafety(t *testing.T) {
	parent := canonicalTempDir(t)
	emptyRoot := filepath.Join(parent, "empty")
	if err := os.MkdirAll(emptyRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	emptyRaw, err := LoadContext(emptyRoot).JSON()
	if err != nil {
		t.Fatal(err)
	}
	if emptyRaw != `{"workspace":`+mustStringJSON(t, emptyRoot)+`,"conventions":[],"skills":[],"omitted":0}` {
		t.Fatalf("empty context: %s", emptyRaw)
	}

	root := filepath.Join(parent, "ws")
	agents := filepath.Join(root, "AGENTS.md")
	claude := filepath.Join(root, "CLAUDE.md")
	writeFile(t, agents, "rules v1\n")
	writeFile(t, claude, "claude v1\n")
	skillPath := writeSkill(t, root, "demo", "---\nname: demo\ndescription: Skill v1\n---\nSKILL_SECRET\n")

	ctx1 := LoadContext(root)
	raw1, err := ctx1.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw1, "SKILL_SECRET") {
		t.Fatalf("skill body leaked into workspace context: %s", raw1)
	}
	var payload1 map[string]any
	if err := json.Unmarshal([]byte(raw1), &payload1); err != nil {
		t.Fatal(err)
	}
	convs1 := conventionsOf(t, payload1)
	if len(convs1) != 2 || convs1[0]["name"] != "AGENTS.md" || convs1[0]["content"] != "rules v1\n" || convs1[0]["truncated"] != false {
		t.Fatalf("unexpected conventions1: %#v", convs1)
	}
	if convs1[1]["name"] != "CLAUDE.md" || convs1[1]["content"] != "claude v1\n" {
		t.Fatalf("unexpected claude1: %#v", convs1)
	}
	if skillsOf(t, payload1)[0]["description"] != "Skill v1" {
		t.Fatalf("unexpected skills1: %#v", payload1)
	}

	// Edit AGENTS.md and SKILL.md and confirm LoadContext sees both updates immediately.
	writeFile(t, agents, "rules v2\n")
	bumpMtime(t, agents)
	writeFile(t, skillPath, "---\nname: demo\ndescription: Skill v2\n---\nSKILL_SECRET_2\n")
	bumpMtime(t, skillPath)

	raw2, err := LoadContext(root).JSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw2, "SKILL_SECRET_2") {
		t.Fatalf("skill body leaked after edit: %s", raw2)
	}
	var payload2 map[string]any
	if err := json.Unmarshal([]byte(raw2), &payload2); err != nil {
		t.Fatal(err)
	}
	if conventionsOf(t, payload2)[0]["content"] != "rules v2\n" || skillsOf(t, payload2)[0]["description"] != "Skill v2" {
		t.Fatalf("expected live update, got %s", raw2)
	}

	// Symlink escape and sensitive path conventions must be skipped cleanly.
	outside := filepath.Join(parent, "outside.md")
	writeFile(t, outside, "OUTSIDE_SECRET\n")
	_ = os.Remove(agents)
	if err := os.Symlink(outside, agents); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(claude)
	if err := os.Symlink(filepath.Join(root, "missing.md"), claude); err != nil {
		t.Fatal(err)
	}
	escapedRaw, err := LoadContext(root).JSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(escapedRaw, "OUTSIDE_SECRET") {
		t.Fatalf("outside convention leaked: %s", escapedRaw)
	}
	var escapedPayload map[string]any
	if err := json.Unmarshal([]byte(escapedRaw), &escapedPayload); err != nil {
		t.Fatal(err)
	}
	if len(conventionsOf(t, escapedPayload)) != 0 {
		t.Fatalf("expected escaped/dangling conventions skipped: %s", escapedRaw)
	}

	_ = os.Remove(agents)
	writeFile(t, agents, "SENSITIVE_SECRET\n")
	t.Setenv("GEMINI_HANDS_HOME", agents)
	sensRaw, err := LoadContext(root).JSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sensRaw, "SENSITIVE_SECRET") {
		t.Fatalf("sensitive convention leaked: %s", sensRaw)
	}
}

func TestWorkspaceContextTruncationBinaryAndJSONBudget(t *testing.T) {
	root := canonicalTempDir(t)
	agents := filepath.Join(root, "AGENTS.md")
	for _, unit := range []string{"a", "中", "🚀"} {
		body := "p" + strings.Repeat(unit, MaxConventionContentBytes/len(unit)+10)
		writeFile(t, agents, body)
		bumpMtime(t, agents)
		raw, err := LoadContext(root).JSON()
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			t.Fatal(err)
		}
		conv := conventionsOf(t, payload)[0]
		content := conv["content"].(string)
		if conv["truncated"] != true || len(content) > MaxConventionContentBytes || !utf8.ValidString(content) || strings.Contains(content, "\ufffd") {
			t.Fatalf("bad truncation for %q: truncated=%v len=%d valid=%v", unit, conv["truncated"], len(content), utf8.ValidString(content))
		}
	}

	if err := os.WriteFile(agents, []byte("ELF\x00binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	bumpMtime(t, agents)
	binRaw, err := LoadContext(root).JSON()
	if err != nil {
		t.Fatal(err)
	}
	var binPayload map[string]any
	if err := json.Unmarshal([]byte(binRaw), &binPayload); err != nil {
		t.Fatal(err)
	}
	binConv := conventionsOf(t, binPayload)[0]
	if binConv["content"] != binaryConventionNote || binConv["truncated"] != true {
		t.Fatalf("unexpected binary convention: %#v", binConv)
	}

	// 56 KiB JSON budget trims skills into omitted, and tight budget trims convention content on UTF-8 boundary.
	skills := make([]Skill, 40)
	for i := range skills {
		skills[i] = Skill{
			Name:        "s" + pad(i),
			Description: strings.Repeat("d", 120),
			Path:        "/work/" + strings.Repeat("p", 2000) + "/" + itoa(i),
		}
	}
	wide := WorkspaceContext{
		Workspace: "/work",
		Conventions: []ConventionContext{
			{Name: "AGENTS.md", Path: "/work/AGENTS.md", Content: strings.Repeat("中", 4000), Truncated: false},
			{Name: "CLAUDE.md", Path: "/work/CLAUDE.md", Content: strings.Repeat("🚀", 2000), Truncated: false},
		},
		Skills: skills,
	}
	wideRaw, err := wide.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if len(wideRaw) > maxContextJSONBytes {
		t.Fatalf("exceeded 56 KiB budget: %d", len(wideRaw))
	}
	var widePayload map[string]any
	if err := json.Unmarshal([]byte(wideRaw), &widePayload); err != nil {
		t.Fatal(err)
	}
	if widePayload["omitted"].(float64) <= 0 || len(skillsOf(t, widePayload)) >= 40 || conventionsOf(t, widePayload)[0]["truncated"] != false {
		t.Fatalf("unexpected wide trim: omitted=%v skills=%d", widePayload["omitted"], len(skillsOf(t, widePayload)))
	}

	tightRaw, err := wide.jsonWithin(400)
	if err != nil {
		t.Fatal(err)
	}
	if len(tightRaw) > 400 {
		t.Fatalf("tight exceeded 400 bytes: %d", len(tightRaw))
	}
	var tightPayload map[string]any
	if err := json.Unmarshal([]byte(tightRaw), &tightPayload); err != nil {
		t.Fatal(err)
	}
	if len(skillsOf(t, tightPayload)) != 0 || tightPayload["omitted"].(float64) != 40 {
		t.Fatalf("unexpected tight skills: %#v", tightPayload)
	}
	for _, conv := range conventionsOf(t, tightPayload) {
		c := conv["content"].(string)
		if conv["truncated"] != true || !utf8.ValidString(c) || strings.Contains(c, "\ufffd") {
			t.Fatalf("unexpected tight convention: %#v", conv)
		}
	}
}

func conventionsOf(t *testing.T, payload map[string]any) []map[string]any {
	t.Helper()
	raw, ok := payload["conventions"].([]any)
	if !ok {
		t.Fatalf("conventions %#v", payload["conventions"])
	}
	out := make([]map[string]any, len(raw))
	for i, item := range raw {
		out[i] = item.(map[string]any)
	}
	return out
}

func bumpMtime(t *testing.T, path string) {
	t.Helper()
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
}

func mustStringJSON(t *testing.T, s string) string {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func guideSized() string {
	// Match the production budget check against a guide the size of the real one.
	return strings.Repeat("g", 1100) + "\n"
}

func indexed(t *testing.T, root string) (string, map[string]any) {
	t.Helper()
	index := Load(root)
	return Render("GUIDE\n", root, index), decode(t, index)
}

func decode(t *testing.T, index Index) map[string]any {
	t.Helper()
	raw, err := index.JSON()
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func skillsOf(t *testing.T, payload map[string]any) []map[string]any {
	t.Helper()
	raw, ok := payload["skills"].([]any)
	if !ok {
		t.Fatalf("skills %#v", payload["skills"])
	}
	out := make([]map[string]any, len(raw))
	for i, item := range raw {
		out[i] = item.(map[string]any)
	}
	return out
}

func skillNames(t *testing.T, payload map[string]any) []string {
	t.Helper()
	skills := skillsOf(t, payload)
	names := make([]string, len(skills))
	for i, item := range skills {
		names[i] = item["name"].(string)
	}
	return names
}

func mustJSON(t *testing.T, payload map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func writeSkill(t *testing.T, root, directory, body string) string {
	t.Helper()
	return writeNestedSkill(t, root, ".agents", directory, body)
}

func writeNestedSkill(t *testing.T, root, parent, directory, body string) string {
	t.Helper()
	path := filepath.Join(root, parent, "skills", directory, "SKILL.md")
	writeFile(t, path, body)
	return path
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func pad(number int) string {
	text := "00" + itoa(number)
	return text[len(text)-3:]
}

func itoa(number int) string {
	if number == 0 {
		return "0"
	}
	var digits []byte
	for number > 0 {
		digits = append([]byte{byte('0' + number%10)}, digits...)
		number /= 10
	}
	return string(digits)
}
