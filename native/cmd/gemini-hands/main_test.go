package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/luckfu/gemini-hands/native/internal/i18n"
	"github.com/luckfu/gemini-hands/native/internal/tunnel"
)

func TestDevNullIsNotATTY(t *testing.T) {
	file, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		t.Fatal("/dev/null was not a character device; the old check would not have misfired")
	}
	if fileIsTerminal(file) {
		t.Fatal("/dev/null looked like a terminal")
	}
}

func TestStdioMCPConfigJSON(t *testing.T) {
	t.Setenv("GEMINI_HANDS_HOME", t.TempDir())

	raw := stdioMCPConfigJSON(stdioStartupOptions{
		Command:   "/usr/local/bin/gemini-hands",
		Workspace: "/work/demo",
	})
	var parsed map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("invalid stdio config JSON: %v\n%s", err, raw)
	}
	entry := parsed["mcpServers"]["gemini-hands"]
	if entry["command"] != "/usr/local/bin/gemini-hands" {
		t.Fatalf("unexpected command: %#v", entry)
	}
	args, _ := entry["args"].([]any)
	if len(args) != 3 || args[0] != "stdio" || args[1] != "--workspace" || args[2] != "/work/demo" {
		t.Fatalf("unexpected default args: %#v", args)
	}

	rawCustom := stdioMCPConfigJSON(stdioStartupOptions{
		Command:        "",
		Workspace:      "/work/demo",
		HoldMs:         12000,
		DisableAudit:   true,
		DisableSandbox: true,
	})
	var custom map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte(rawCustom), &custom); err != nil {
		t.Fatalf("invalid custom stdio config JSON: %v\n%s", err, rawCustom)
	}
	customEntry := custom["mcpServers"]["gemini-hands"]
	if customEntry["command"] != "gemini-hands" {
		t.Fatalf("expected fallback command name, got %#v", customEntry["command"])
	}
	customArgsText := rawCustom
	for _, flag := range []string{"--hold-ms", "12000", "--no-audit-log", "--no-sandbox"} {
		if !strings.Contains(customArgsText, flag) {
			t.Fatalf("expected flag %q in %s", flag, customArgsText)
		}
	}

	roRaw := stdioMCPConfigJSON(stdioStartupOptions{
		Command:   "gemini-hands",
		Workspace: "/work/demo",
		SandboxRO: []string{"/opt/cfg", "/home/me/.npmrc"},
	})
	for _, want := range []string{"--sandbox-ro", "/opt/cfg", "/home/me/.npmrc"} {
		if !strings.Contains(roRaw, want) {
			t.Fatalf("expected %q in %s", want, roRaw)
		}
	}
	if strings.Contains(stdioMCPConfigJSON(stdioStartupOptions{
		Command:        "gemini-hands",
		Workspace:      "/work/demo",
		DisableSandbox: true,
		SandboxRO:      []string{"/opt/cfg"},
	}), "--sandbox-ro") {
		t.Fatalf("--sandbox-ro should be omitted when --no-sandbox is set")
	}

	summary := formatStdioStartup(stdioStartupOptions{
		Command:     "gemini-hands",
		Workspace:   "/work/demo",
		AuditPath:   "/tmp/audit.jsonl",
		SandboxMode: "seatbelt",
		SandboxRO:   []string{"/opt/cfg"},
	})
	for _, want := range []string{"Workspace: /work/demo", "Sandbox:   seatbelt", "Sandbox RO: /opt/cfg", "Audit log: /tmp/audit.jsonl", `"mcpServers"`, `"gemini-hands"`, "--audit-log"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("missing %q in stdio startup summary:\n%s", want, summary)
		}
	}

	t.Setenv("GEMINI_HANDS_SANDBOX_RO", strings.Join([]string{"/env/one", "/env/two"}, string(os.PathListSeparator)))
	mergedRO := resolveSandboxRO([]string{"/flag/one"})
	if len(mergedRO) != 3 || mergedRO[0] != "/env/one" || mergedRO[1] != "/env/two" || mergedRO[2] != "/flag/one" {
		t.Fatalf("unexpected resolveSandboxRO: %#v", mergedRO)
	}
}

func TestHTTPMCPConfigJSON(t *testing.T) {
	raw := httpMCPConfigJSON("http://127.0.0.1:7676/mcp")
	var parsed map[string]map[string]map[string]string
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("invalid http config JSON: %v\n%s", err, raw)
	}
	if parsed["mcpServers"]["gemini-hands"]["url"] != "http://127.0.0.1:7676/mcp" {
		t.Fatalf("unexpected http config: %#v", parsed)
	}
	summary := formatHTTPStartupConfig("/work/demo", "none", "", "https://example.ts.net/mcp")
	for _, want := range []string{"Workspace: /work/demo", "Sandbox:   none", "Audit log: disabled", "https://example.ts.net/mcp", `"mcpServers"`} {
		if !strings.Contains(summary, want) {
			t.Fatalf("missing %q in http startup summary:\n%s", want, summary)
		}
	}
}

func TestHelpOutputsAreComplete(t *testing.T) {
	for _, lang := range []string{"en", "zh"} {
		help := i18n.TLang(lang, "cli.help", nil)
		for _, want := range []string{"stdio", "--workspace", "GEMINI_HANDS_NO_SANDBOX", "mcpServers"} {
			if !strings.Contains(help, want) {
				t.Fatalf("cli.help (%s) missing %q:\n%s", lang, want, help)
			}
		}
	}

	var stdioBuf bytes.Buffer
	stdioFS, _ := newStdioFlagSet(&stdioBuf)
	if err := stdioFS.Parse([]string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp for stdio -h, got %v", err)
	}
	stdioOut := stdioBuf.String()
	for _, want := range []string{"Usage: gemini-hands stdio", "GEMINI_HANDS_NO_SANDBOX", "mcpServers"} {
		if !strings.Contains(stdioOut, want) {
			t.Fatalf("stdio -h missing %q:\n%s", want, stdioOut)
		}
	}

	var serveBuf bytes.Buffer
	serveFS, _ := newServeFlagSet(&serveBuf)
	serveFS.VisitAll(func(f *flag.Flag) {
		if strings.TrimSpace(f.Usage) == "" {
			t.Fatalf("serve flag -%s has empty usage", f.Name)
		}
	})
	if err := serveFS.Parse([]string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp for serve -h, got %v", err)
	}
	if !strings.Contains(serveBuf.String(), "Usage: gemini-hands serve") {
		t.Fatalf("serve -h missing usage:\n%s", serveBuf.String())
	}

	var helpBuf bytes.Buffer
	if code := runHelp([]string{"stdio"}, &helpBuf); code != 0 || !strings.Contains(helpBuf.String(), "Usage: gemini-hands stdio") {
		t.Fatalf("runHelp stdio failed: code=%d out=%s", code, helpBuf.String())
	}
	helpBuf.Reset()
	if code := runHelp([]string{"serve"}, &helpBuf); code != 0 || !strings.Contains(helpBuf.String(), "Usage: gemini-hands serve") {
		t.Fatalf("runHelp serve failed: code=%d out=%s", code, helpBuf.String())
	}
	helpBuf.Reset()
	if code := runHelp([]string{"tunnel"}, &helpBuf); code != 0 || !strings.Contains(helpBuf.String(), "Usage: gemini-hands tunnel") {
		t.Fatalf("runHelp tunnel failed: code=%d out=%s", code, helpBuf.String())
	}
	for _, want := range []string{"--protocol", "HTTPS_PROXY", "--proxy", "--quick", "trycloudflare"} {
		if !strings.Contains(helpBuf.String(), want) {
			t.Fatalf("tunnel help missing %q:\n%s", want, helpBuf.String())
		}
	}
}

func TestHTTPMCPConfigWithBearerJSON(t *testing.T) {
	raw := httpMCPConfigWithBearerJSON("https://mcp.example.com/mcp", "gh_secret_123")
	var parsed map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, raw)
	}
	entry := parsed["mcpServers"]["gemini-hands"]
	if entry["url"] != "https://mcp.example.com/mcp" {
		t.Fatalf("unexpected url: %#v", entry)
	}
	headers, _ := entry["headers"].(map[string]any)
	if headers["Authorization"] != "Bearer gh_secret_123" {
		t.Fatalf("unexpected headers: %#v", headers)
	}
}

func TestTunnelBindStatusUnbindRoundTrip(t *testing.T) {
	t.Setenv("GEMINI_HANDS_HOME", t.TempDir())
	t.Setenv("GEMINI_SPACE_HOME", "")

	tok := base64.StdEncoding.EncodeToString([]byte(`{"a":"acc-test","t":"tun-test-id","s":"sec-test"}`))
	if code := runTunnel([]string{"bind", "--token", tok, "--domain", "https://mcp.example.com", "--port", "7890", "--protocol", "http2", "--proxy", "http://127.0.0.1:7890", "--generate-bearer-token"}); code != 0 {
		t.Fatalf("tunnel bind failed with code %d", code)
	}
	b, err := tunnel.LoadBinding()
	if err != nil {
		t.Fatalf("LoadBinding failed: %v", err)
	}
	if b.TunnelID != "tun-test-id" || b.Domain != "https://mcp.example.com" || b.Port != 7890 || b.Protocol != "http2" || b.Proxy != "http://127.0.0.1:7890" || !strings.HasPrefix(b.BearerToken, "gh_") {
		t.Fatalf("unexpected binding: %+v", b)
	}
	if code := runTunnel([]string{"status"}); code != 0 {
		t.Fatalf("tunnel status failed with code %d", code)
	}
	if code := runTunnel([]string{"bind", "--token", tok, "--protocol", "bogus"}); code == 0 {
		t.Fatal("expected invalid --protocol to return non-zero")
	}
	if code := runTunnel([]string{"unbind"}); code != 0 {
		t.Fatalf("tunnel unbind failed with code %d", code)
	}
	if _, err := tunnel.LoadBinding(); !errors.Is(err, tunnel.ErrBindingNotFound) {
		t.Fatalf("expected ErrBindingNotFound after unbind, got %v", err)
	}
}

func TestTunnelStartFallsBackToTryCloudflareWithoutToken(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake binary test runs on unix")
	}
	home := t.TempDir()
	t.Setenv("GEMINI_HANDS_HOME", home)
	t.Setenv("GEMINI_SPACE_HOME", "")
	t.Setenv("CLOUDFLARE_TUNNEL_TOKEN", "")

	argsLog := filepath.Join(home, "cli-quick-argv.txt")
	fakeBin := filepath.Join(home, "fake-cloudflared")
	script := `#!/bin/sh
printf '%s\n' "$*" > "` + argsLog + `"
echo '2026-12-04T10:00:00Z INF |  https://cli-fallback.trycloudflare.com  |'
sleep 0.2
exit 0
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GEMINI_HANDS_CLOUDFLARED", fakeBin)

	origStdout := os.Stdout
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = wPipe
	code := runTunnel([]string{"start", "--proxy-only", "--port", "17676", "--protocol", "http2"})
	_ = wPipe.Close()
	os.Stdout = origStdout
	outBytes, _ := io.ReadAll(rPipe)
	_ = rPipe.Close()
	outText := string(outBytes)

	if code != 0 {
		t.Fatalf("expected tunnel start fallback without token to succeed, got code %d\n%s", code, outText)
	}
	for _, want := range []string{
		"Public Domain:   cli-fallback.trycloudflare.com",
		"Public Origin:   https://cli-fallback.trycloudflare.com",
		"Public MCP URL:  https://cli-fallback.trycloudflare.com/mcp",
	} {
		if !strings.Contains(outText, want) {
			t.Fatalf("expected %q in tunnel start output:\n%s", want, outText)
		}
	}
	argvData, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(argvData)); got != "tunnel --url http://127.0.0.1:17676 --no-autoupdate --protocol http2" {
		t.Fatalf("unexpected fallback cloudflared args: %q", got)
	}
}

func TestPrintTunnelBannerAndRunTunnelURL(t *testing.T) {
	var buf bytes.Buffer
	printTunnelBanner(&buf, "Cloudflare Tunnel Ready (trycloudflare — temporary)", "https://abc-xyz.trycloudflare.com", "127.0.0.1", 7676, false)
	out := buf.String()
	for _, want := range []string{
		"Public Domain:   abc-xyz.trycloudflare.com",
		"Public Origin:   https://abc-xyz.trycloudflare.com",
		"Public MCP URL:  https://abc-xyz.trycloudflare.com/mcp",
		"Web Console:     https://abc-xyz.trycloudflare.com/web",
		"Local HTTP:      http://127.0.0.1:7676/mcp",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("banner missing %q:\n%s", want, out)
		}
	}

	home := t.TempDir()
	t.Setenv("GEMINI_HANDS_HOME", home)
	t.Setenv("GEMINI_SPACE_HOME", "")

	// No binding and not running -> exit 1
	if code := runTunnel([]string{"url"}); code == 0 {
		t.Fatal("expected tunnel url to fail when no binding or live state exists")
	}

	// Active live state -> both `tunnel url` and `gemini-hands url` print public MCP URL
	if err := tunnel.RecordState(tunnel.State{
		Mode:      "integrated",
		PID:       os.Getpid(),
		TunnelID:  "trycloudflare",
		PublicURL: "https://live-demo.trycloudflare.com",
	}); err != nil {
		t.Fatal(err)
	}
	defer tunnel.ClearState(true)

	origStdout := os.Stdout
	r1, w1, _ := os.Pipe()
	os.Stdout = w1
	c1 := runTunnel([]string{"url"})
	_ = w1.Close()
	os.Stdout = origStdout
	b1, _ := io.ReadAll(r1)
	_ = r1.Close()
	if c1 != 0 || strings.TrimSpace(string(b1)) != "https://live-demo.trycloudflare.com/mcp" {
		t.Fatalf("unexpected tunnel url output: code=%d out=%q", c1, string(b1))
	}

	r2, w2, _ := os.Pipe()
	os.Stdout = w2
	c2 := runURL()
	_ = w2.Close()
	os.Stdout = origStdout
	b2, _ := io.ReadAll(r2)
	_ = r2.Close()
	if c2 != 0 || strings.TrimSpace(string(b2)) != "https://live-demo.trycloudflare.com/mcp" {
		t.Fatalf("unexpected root url output: code=%d out=%q", c2, string(b2))
	}
}
