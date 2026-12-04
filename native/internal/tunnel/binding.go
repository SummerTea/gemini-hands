package tunnel

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/luckfu/gemini-hands/native/internal/config"
)

// ErrBindingNotFound means tunnel.json does not exist yet.
var ErrBindingNotFound = errors.New("tunnel binding not found")

// TokenInfo describes a decoded Cloudflare Tunnel token without exposing its secret.
type TokenInfo struct {
	Token      string
	AccountTag string
	TunnelID   string
}

// Binding is the persisted Cloudflare Named Tunnel binding stored in tunnel.json.
type Binding struct {
	Provider    string `json:"provider"`
	Token       string `json:"token"`
	TunnelID    string `json:"tunnelId"`
	AccountTag  string `json:"accountTag"`
	Domain      string `json:"domain,omitempty"`
	Port        int    `json:"port,omitempty"`
	Workspace   string `json:"workspace,omitempty"`
	BearerToken string `json:"bearerToken,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	Proxy       string `json:"proxy,omitempty"`
	UpdatedAt   string `json:"updatedAt"`
}

type cfTokenPayload struct {
	A string `json:"a"`
	T string `json:"t"`
	S string `json:"s"`
}

// BindingPath returns ~/.gemini-hands/tunnel.json.
func BindingPath() string {
	return filepath.Join(config.Dir(), "tunnel.json")
}

// ParseCloudflareToken extracts and validates a Cloudflare Tunnel token.
// Accepts raw base64 tokens as well as pasted `cloudflared service install <tok>`,
// `cloudflared tunnel run --token <tok>`, or `TUNNEL_TOKEN=<tok>` snippets.
func ParseCloudflareToken(raw string) (TokenInfo, error) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.Trim(trimmed, `"'`)
	if trimmed == "" {
		return TokenInfo{}, &config.Error{Msg: "Cloudflare tunnel token is empty"}
	}

	candidates := collectTokenCandidates(trimmed)
	for _, cand := range candidates {
		if info, ok := decodeCFToken(cand); ok {
			return info, nil
		}
	}
	return TokenInfo{}, &config.Error{
		Msg: "invalid Cloudflare tunnel token (expected base64 JSON containing account tag, tunnel ID, and secret)",
	}
}

func collectTokenCandidates(trimmed string) []string {
	var candidates []string
	add := func(s string) {
		s = strings.TrimSpace(strings.Trim(s, `"'`))
		if s != "" {
			candidates = append(candidates, s)
		}
	}

	fields := strings.Fields(trimmed)
	for i, field := range fields {
		clean := strings.Trim(field, `"'`)
		if strings.HasPrefix(clean, "TUNNEL_TOKEN=") {
			add(strings.TrimPrefix(clean, "TUNNEL_TOKEN="))
		} else if strings.HasPrefix(clean, "--token=") {
			add(strings.TrimPrefix(clean, "--token="))
		} else if (clean == "--token" || clean == "-t" || clean == "install") && i+1 < len(fields) {
			add(fields[i+1])
		}
	}
	if len(fields) == 1 {
		add(fields[0])
	} else {
		for _, field := range fields {
			add(field)
		}
	}
	return candidates
}

func decodeCFToken(tok string) (TokenInfo, bool) {
	if strings.ContainsAny(tok, " \t\r\n") || len(tok) < 16 {
		return TokenInfo{}, false
	}
	encodings := []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	}
	for _, enc := range encodings {
		decoded, err := enc.DecodeString(tok)
		if err != nil {
			continue
		}
		var payload cfTokenPayload
		if err := json.Unmarshal(decoded, &payload); err != nil {
			continue
		}
		if strings.TrimSpace(payload.A) == "" || strings.TrimSpace(payload.T) == "" || strings.TrimSpace(payload.S) == "" {
			continue
		}
		return TokenInfo{
			Token:      tok,
			AccountTag: strings.TrimSpace(payload.A),
			TunnelID:   strings.TrimSpace(payload.T),
		}, true
	}
	return TokenInfo{}, false
}

// MaskSecret obscures a secret for display, keeping only prefix/suffix when long enough.
func MaskSecret(s string) string {
	s = strings.TrimSpace(s)
	if len(s) < 14 {
		return "****"
	}
	return s[:6] + "..." + s[len(s)-4:]
}

// GenerateBearerToken returns a random static Bearer token prefixed with gh_.
func GenerateBearerToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate bearer token: %w", err)
	}
	return "gh_" + base64.RawURLEncoding.EncodeToString(buf), nil
}

// LoadBinding reads and validates tunnel.json. Missing files return ErrBindingNotFound.
func LoadBinding() (Binding, error) {
	path := BindingPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Binding{}, ErrBindingNotFound
		}
		return Binding{}, &config.Error{Msg: fmt.Sprintf("cannot read %s: %v", path, err)}
	}
	var b Binding
	if err := json.Unmarshal(data, &b); err != nil {
		return Binding{}, &config.Error{Msg: fmt.Sprintf("tunnel binding is not valid JSON: %s", path)}
	}
	if strings.TrimSpace(b.Token) == "" {
		return Binding{}, &config.Error{Msg: fmt.Sprintf("tunnel binding missing token: %s", path)}
	}
	info, err := ParseCloudflareToken(b.Token)
	if err != nil {
		return Binding{}, err
	}
	b.Token = info.Token
	if b.TunnelID == "" {
		b.TunnelID = info.TunnelID
	}
	if b.AccountTag == "" {
		b.AccountTag = info.AccountTag
	}
	if b.Provider == "" {
		b.Provider = "cloudflare"
	}
	return b, nil
}

// SaveBinding validates and writes tunnel.json with mode 0600.
func SaveBinding(b Binding) (string, error) {
	info, err := ParseCloudflareToken(b.Token)
	if err != nil {
		return "", err
	}
	b.Provider = "cloudflare"
	b.Token = info.Token
	b.TunnelID = info.TunnelID
	b.AccountTag = info.AccountTag
	if strings.TrimSpace(b.Domain) != "" {
		norm, err := NormalizePublicDomain(b.Domain)
		if err != nil {
			return "", err
		}
		b.Domain = norm
	} else {
		b.Domain = ""
	}
	if b.Port < 0 || b.Port > 65535 {
		return "", &config.Error{Msg: fmt.Sprintf("port must be from 1 to 65535, got %d", b.Port)}
	}
	if strings.TrimSpace(b.Workspace) != "" {
		ws, err := config.ExpandWorkspace(b.Workspace)
		if err != nil {
			return "", err
		}
		b.Workspace = ws
	} else {
		b.Workspace = ""
	}
	b.BearerToken = strings.TrimSpace(b.BearerToken)
	normProto, err := NormalizeProtocol(b.Protocol)
	if err != nil {
		return "", err
	}
	b.Protocol = normProto
	normProxy, err := NormalizeProxyURL(b.Proxy)
	if err != nil {
		return "", err
	}
	b.Proxy = normProxy
	b.UpdatedAt = time.Now().UTC().Format(time.RFC3339)

	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		return "", err
	}
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return "", err
	}
	raw = append(raw, '\n')
	path := BindingPath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return path, nil
}

// DeleteBinding removes tunnel.json if present.
func DeleteBinding() (bool, error) {
	path := BindingPath()
	err := os.Remove(path)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

// NormalizePublicDomain normalizes a user-supplied https domain (accepting bare hosts or https://host/mcp).
func NormalizePublicDomain(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", nil
	}
	if !strings.Contains(text, "://") {
		text = "https://" + text
	}
	norm, err := normalize(text)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(norm, "https://") {
		return "", &config.Error{Msg: "tunnel domain must use https://"}
	}
	return norm, nil
}

// NormalizeProtocol validates a cloudflared transport protocol ("", "auto", "http2", "quic").
func NormalizeProtocol(raw string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(raw))
	switch p {
	case "", "auto", "http2", "quic":
		return p, nil
	default:
		return "", &config.Error{
			Msg: fmt.Sprintf("tunnel protocol must be auto, http2, or quic (got %q)", raw),
		}
	}
}

// NormalizeProxyURL validates an outbound proxy URL (http, https, socks5, socks5h).
func NormalizeProxyURL(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", nil
	}
	parsed, err := url.Parse(text)
	if err != nil || parsed.Host == "" {
		return "", &config.Error{
			Msg: fmt.Sprintf("invalid proxy URL %q (expected e.g. http://127.0.0.1:7890 or socks5://127.0.0.1:1080)", raw),
		}
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", &config.Error{
			Msg: fmt.Sprintf("unsupported proxy scheme %q (expected http, https, socks5, or socks5h)", parsed.Scheme),
		}
	}
	parsed.Scheme = scheme
	return parsed.String(), nil
}

// MaskProxyURL redacts any password in proxy userinfo before printing.
func MaskProxyURL(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	parsed, err := url.Parse(text)
	if err != nil || parsed.User == nil {
		return text
	}
	user := parsed.User.Username()
	if _, hasPass := parsed.User.Password(); hasPass {
		parsed.User = url.UserPassword(user, "***")
		// url.UserPassword URL-encodes "***", so render manually for clean display.
		hostPort := parsed.Host
		path := parsed.RequestURI()
		if path == "/" {
			path = ""
		}
		return parsed.Scheme + "://" + user + ":***@" + hostPort + path
	}
	return parsed.String()
}

// ResolveEnvProxy returns the first configured outbound proxy URL and its env var name.
func ResolveEnvProxy() (urlStr string, envName string) {
	for _, name := range []string{
		"GEMINI_HANDS_TUNNEL_PROXY",
		"HTTPS_PROXY",
		"https_proxy",
		"ALL_PROXY",
		"all_proxy",
		"HTTP_PROXY",
		"http_proxy",
	} {
		if val := strings.TrimSpace(os.Getenv(name)); val != "" {
			return val, name
		}
	}
	return "", ""
}
