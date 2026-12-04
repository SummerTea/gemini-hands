package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/luckfu/gemini-hands/native/internal/auth"
	"github.com/luckfu/gemini-hands/native/internal/config"
	"github.com/luckfu/gemini-hands/native/internal/i18n"
	"github.com/luckfu/gemini-hands/native/internal/instance"
	"github.com/luckfu/gemini-hands/native/internal/runtime"
	"github.com/luckfu/gemini-hands/native/internal/server"
	"github.com/luckfu/gemini-hands/native/internal/tunnel"
)

func runTunnel(args []string) int {
	if len(args) == 0 {
		tunnelUsage(os.Stdout)
		return 0
	}
	switch args[0] {
	case "-h", "--help", "help":
		tunnelUsage(os.Stdout)
		return 0
	case "bind":
		return runTunnelBind(args[1:])
	case "start", "run":
		return runTunnelStart(args[1:])
	case "status":
		return runTunnelStatus()
	case "url":
		return runTunnelURL()
	case "stop":
		return runTunnelStop()
	case "unbind":
		return runTunnelUnbind()
	case "install", "cloudflared":
		return runTunnelInstall(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "Unknown tunnel subcommand: %s\n\n", args[0])
		tunnelUsage(os.Stderr)
		return 2
	}
}

func tunnelUsage(out io.Writer) {
	fmt.Fprintln(out, "Usage: gemini-hands tunnel <subcommand> [flags]")
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "Expose local Gemini Hands MCP service via Cloudflare Tunnel (Named Tunnel with token, or temporary trycloudflare.com without token).")
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "Subcommands:")
	fmt.Fprintln(out, "  bind [flags]       Save and validate a Cloudflare Tunnel token (~/.gemini-hands/tunnel.json)")
	fmt.Fprintln(out, "  start [flags]      Start local MCP HTTP + Cloudflare Tunnel (Named Tunnel if bound, else trycloudflare.com)")
	fmt.Fprintln(out, "  status             Show tunnel binding, running state, and cloudflared binary status")
	fmt.Fprintln(out, "  url                Print the active public MCP URL (or bound domain URL)")
	fmt.Fprintln(out, "  stop               Stop the running tunnel / attached HTTP server")
	fmt.Fprintln(out, "  unbind             Remove the saved Cloudflare Tunnel token binding")
	fmt.Fprintln(out, "  install [--force]  Pre-install or update the managed cloudflared binary")
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "Quick start:")
	fmt.Fprintln(out, "  # Zero-setup temporary public URL (trycloudflare.com):")
	fmt.Fprintln(out, "  gemini-hands tunnel start --workspace /abs/path/to/project")
	fmt.Fprintln(out, "  # Or bind your own Cloudflare Tunnel token for a fixed domain:")
	fmt.Fprintln(out, "  gemini-hands tunnel bind --token <CF_TUNNEL_TOKEN>")
	fmt.Fprintln(out, "  gemini-hands tunnel start --workspace /abs/path/to/project")
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "Options:")
	fmt.Fprintln(out, "  bind:")
	fmt.Fprintln(out, "    --token <token>              Cloudflare Tunnel token (or env CLOUDFLARE_TUNNEL_TOKEN)")
	fmt.Fprintln(out, "    --token-stdin                Read Cloudflare Tunnel token from stdin")
	fmt.Fprintln(out, "    --domain <https://host>      Optional custom domain (auto-detected on start if omitted)")
	fmt.Fprintln(out, "    --port <port>                Optional local listen port (auto-detected or 7676)")
	fmt.Fprintln(out, "    --workspace <dir>            Optional default workspace directory")
	fmt.Fprintln(out, "    --protocol <auto|http2|quic> Default cloudflared transport protocol")
	fmt.Fprintln(out, "    --proxy <url>                Default outbound proxy URL (http/https/socks5)")
	fmt.Fprintln(out, "    --clear-proxy                Remove saved outbound proxy URL")
	fmt.Fprintln(out, "    --bearer-token <token|auto>  Optional static Bearer token for MCP clients")
	fmt.Fprintln(out, "    --generate-bearer-token      Generate a new random static Bearer token")
	fmt.Fprintln(out, "    --clear-bearer-token         Remove saved static Bearer token")
	fmt.Fprintln(out, "  start:")
	fmt.Fprintln(out, "    --quick                      Use temporary trycloudflare.com even if a token is bound")
	fmt.Fprintln(out, "    --proxy-only                 Only start cloudflared forwarding to an existing local server")
	fmt.Fprintln(out, "    --token <token>              Cloudflare tunnel token (defaults to trycloudflare if omitted)")
	fmt.Fprintln(out, "    --domain <https://host>      Override public HTTPS domain")
	fmt.Fprintln(out, "    --port <port>                Local HTTP port to serve or forward to")
	fmt.Fprintln(out, "    --workspace <dir>            Workspace directory bound to MCP server")
	fmt.Fprintln(out, "    --hold-ms <ms>               Command hold timeout in ms")
	fmt.Fprintln(out, "    --protocol <auto|http2|quic> cloudflared transport protocol (http2 uses TCP 443)")
	fmt.Fprintln(out, "    --proxy <url>                Outbound proxy URL for cloudflared (http/https/socks5)")
	fmt.Fprintln(out, "    --bearer-token <token>       Override static Bearer token (or env GEMINI_HANDS_BEARER_TOKEN)")
	fmt.Fprintln(out, "    --audit-log <path>           JSONL audit log path, or off/none")
	fmt.Fprintln(out, "    --no-audit-log               Disable audit log")
	fmt.Fprintln(out, "    --no-sandbox                 Disable OS sandbox for run_command")
	fmt.Fprintln(out, "  install:")
	fmt.Fprintln(out, "    --force                      Force re-download managed cloudflared binary")
	fmt.Fprintln(out, "    --proxy <url>                Outbound proxy URL for downloading cloudflared")
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "Environment variables:")
	fmt.Fprintln(out, "  GEMINI_HANDS_TUNNEL_PROTOCOL   Default --protocol (auto, http2, quic)")
	fmt.Fprintln(out, "  GEMINI_HANDS_TUNNEL_PROXY      Default --proxy URL for cloudflared and download")
	fmt.Fprintln(out, "  HTTPS_PROXY / HTTP_PROXY       Standard proxy env vars honored by cloudflared")
	fmt.Fprintln(out, "  ALL_PROXY / NO_PROXY           (127.0.0.1,localhost,::1 are auto-bypassed)")
}

func runTunnelBind(args []string) int {
	fs := flag.NewFlagSet("tunnel bind", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	tokenFlag := fs.String("token", "", "Cloudflare Tunnel token (or set CLOUDFLARE_TUNNEL_TOKEN)")
	tokenStdin := fs.Bool("token-stdin", false, "Read Cloudflare Tunnel token from stdin")
	domainFlag := fs.String("domain", "", "Public HTTPS hostname (optional; auto-detected from Cloudflare on start)")
	portFlag := fs.Int("port", 0, "Local HTTP port (optional; auto-detected or 7676)")
	workspaceFlag := fs.String("workspace", "", "Default workspace directory")
	protocolFlag := fs.String("protocol", "", "Default cloudflared transport protocol: auto, http2, or quic")
	proxyFlag := fs.String("proxy", "", "Default outbound proxy URL (e.g. http://127.0.0.1:7890)")
	clearProxy := fs.Bool("clear-proxy", false, "Clear saved outbound proxy URL")
	bearerFlag := fs.String("bearer-token", "", "Static Bearer token for standard MCP clients (or 'auto')")
	genBearer := fs.Bool("generate-bearer-token", false, "Generate a random static Bearer token")
	clearBearer := fs.Bool("clear-bearer-token", false, "Clear saved static Bearer token")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	rawToken := strings.TrimSpace(*tokenFlag)
	if rawToken == "" && *tokenStdin {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to read token from stdin: %v\n", err)
			return 1
		}
		rawToken = strings.TrimSpace(string(data))
	}
	if rawToken == "" {
		rawToken = strings.TrimSpace(os.Getenv("CLOUDFLARE_TUNNEL_TOKEN"))
	}
	if rawToken == "" && isTTY() {
		fmt.Fprint(os.Stderr, "Enter Cloudflare Tunnel token: ")
		secretBytes, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to read token: %v\n", err)
			return 1
		}
		rawToken = strings.TrimSpace(string(secretBytes))
	}
	if rawToken == "" {
		fmt.Fprintln(os.Stderr, "tunnel bind requires --token, --token-stdin, or CLOUDFLARE_TUNNEL_TOKEN")
		return 2
	}

	info, err := tunnel.ParseCloudflareToken(rawToken)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	var existing tunnel.Binding
	if loaded, loadErr := tunnel.LoadBinding(); loadErr == nil {
		existing = loaded
	}

	binding := existing
	binding.Provider = "cloudflare"
	binding.Token = info.Token
	binding.TunnelID = info.TunnelID
	binding.AccountTag = info.AccountTag

	if *domainFlag != "" {
		norm, err := tunnel.NormalizePublicDomain(*domainFlag)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		binding.Domain = norm
	}
	if *portFlag != 0 {
		if *portFlag < 1 || *portFlag > 65535 {
			fmt.Fprintf(os.Stderr, "port must be from 1 to 65535, got %d\n", *portFlag)
			return 1
		}
		binding.Port = *portFlag
	}
	if *workspaceFlag != "" {
		ws, err := config.ExpandWorkspace(*workspaceFlag)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		binding.Workspace = ws
	}
	if *protocolFlag != "" {
		proto, err := tunnel.NormalizeProtocol(*protocolFlag)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		binding.Protocol = proto
	}
	if *clearProxy {
		binding.Proxy = ""
	} else if *proxyFlag != "" {
		proxyNorm, err := tunnel.NormalizeProxyURL(*proxyFlag)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		binding.Proxy = proxyNorm
	}

	generatedBearer := ""
	if *clearBearer {
		binding.BearerToken = ""
	} else if *genBearer || strings.EqualFold(strings.TrimSpace(*bearerFlag), "auto") {
		tok, err := tunnel.GenerateBearerToken()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		binding.BearerToken = tok
		generatedBearer = tok
	} else if strings.TrimSpace(*bearerFlag) != "" {
		binding.BearerToken = strings.TrimSpace(*bearerFlag)
	}

	path, err := tunnel.SaveBinding(binding)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	ownerToken, created, err := auth.EnsureOwnerToken()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	fmt.Printf("Saved Cloudflare Tunnel binding to %s (mode 0600)\n", path)
	fmt.Printf("Tunnel ID:    %s\n", binding.TunnelID)
	fmt.Printf("Token:        %s\n", tunnel.MaskSecret(binding.Token))
	if binding.Domain != "" {
		fmt.Printf("Domain:       %s\n", binding.Domain)
	} else {
		fmt.Println("Domain:       auto-detect from Cloudflare ingress on start")
	}
	if binding.Port > 0 {
		fmt.Printf("Local port:   %d\n", binding.Port)
	}
	if binding.Workspace != "" {
		fmt.Printf("Workspace:    %s\n", binding.Workspace)
	}
	if binding.Protocol != "" {
		fmt.Printf("Protocol:     %s\n", binding.Protocol)
	}
	if binding.Proxy != "" {
		fmt.Printf("Proxy:        %s\n", tunnel.MaskProxyURL(binding.Proxy))
	}
	if generatedBearer != "" {
		fmt.Printf("Bearer token: %s (save this; masked in future status output)\n", generatedBearer)
	} else if binding.BearerToken != "" {
		fmt.Printf("Bearer token: %s\n", tunnel.MaskSecret(binding.BearerToken))
	}
	fmt.Printf("Owner token:  %s", ownerToken)
	if created {
		fmt.Print(" (newly generated)")
	}
	fmt.Println()
	fmt.Println("Next: gemini-hands tunnel start")
	return 0
}

func runTunnelStart(args []string) int {
	fs := flag.NewFlagSet("tunnel start", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	tokenFlag := fs.String("token", "", "Override saved Cloudflare Tunnel token")
	domainFlag := fs.String("domain", "", "Override public HTTPS domain")
	portFlag := fs.Int("port", 0, "Local HTTP port to serve or forward to")
	workspaceFlag := fs.String("workspace", "", "Workspace directory bound to MCP server")
	holdFlag := fs.Int("hold-ms", 0, "Wait milliseconds before returning a background task id")
	protocolFlag := fs.String("protocol", "", "cloudflared transport protocol: auto, http2, or quic")
	proxyFlag := fs.String("proxy", "", "Outbound proxy URL for cloudflared (http/https/socks5)")
	bearerFlag := fs.String("bearer-token", "", "Static Bearer token for standard MCP clients")
	quickFlag := fs.Bool("quick", false, "Use a temporary trycloudflare.com quick tunnel even if a token is bound")
	proxyOnly := fs.Bool("proxy-only", false, "Only run cloudflared forwarding to an existing local MCP HTTP server")
	auditLog := fs.String("audit-log", "", "JSONL audit log path, or off/none to disable")
	noAuditLog := fs.Bool("no-audit-log", false, "Disable JSONL audit logging")
	noSandbox := fs.Bool("no-sandbox", false, "Disable OS sandbox for run_command")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if live := tunnel.LiveState(); live != nil {
		fmt.Printf("Tunnel is already running (mode=%s, pid=%d, cloudflared=%d", live.Mode, live.PID, live.CloudflaredPID)
		if live.PublicURL != "" {
			fmt.Printf(", url=%s/mcp", live.PublicURL)
		}
		fmt.Println("). Stop it first with: gemini-hands tunnel stop")
		return 0
	}

	var binding tunnel.Binding
	hasBinding := false
	loaded, err := tunnel.LoadBinding()
	if err == nil {
		binding = loaded
		hasBinding = true
	} else if !errors.Is(err, tunnel.ErrBindingNotFound) {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	rawToken := ""
	if !*quickFlag {
		rawToken = strings.TrimSpace(*tokenFlag)
		if rawToken == "" {
			rawToken = strings.TrimSpace(os.Getenv("CLOUDFLARE_TUNNEL_TOKEN"))
		}
		if rawToken == "" && hasBinding {
			rawToken = binding.Token
		}
	}
	quickMode := *quickFlag || rawToken == ""

	var tokenInfo tunnel.TokenInfo
	if !quickMode {
		tokenInfo, err = tunnel.ParseCloudflareToken(rawToken)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}

	rawProto := strings.TrimSpace(*protocolFlag)
	if rawProto == "" {
		rawProto = strings.TrimSpace(os.Getenv("GEMINI_HANDS_TUNNEL_PROTOCOL"))
	}
	if rawProto == "" {
		rawProto = binding.Protocol
	}
	protocol, err := tunnel.NormalizeProtocol(rawProto)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	rawProxy := strings.TrimSpace(*proxyFlag)
	if rawProxy == "" {
		rawProxy = strings.TrimSpace(os.Getenv("GEMINI_HANDS_TUNNEL_PROXY"))
	}
	if rawProxy == "" {
		rawProxy = binding.Proxy
	}
	proxyURL, err := tunnel.NormalizeProxyURL(rawProxy)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	var cfg config.Config
	hasCfg := false
	if loadedCfg, cfgErr := config.Load(); cfgErr == nil {
		cfg = loadedCfg
		hasCfg = true
		i18n.ApplyConfig(cfg.Language)
	} else if defaults, defErr := config.Defaults(); defErr == nil {
		cfg = defaults
	}

	prefDomain := strings.TrimSpace(*domainFlag)
	if prefDomain == "" {
		prefDomain = binding.Domain
	}

	prefPort := *portFlag
	if prefPort == 0 && binding.Port > 0 {
		prefPort = binding.Port
	}
	if prefPort == 0 && hasCfg && cfg.ListenPort > 0 {
		prefPort = cfg.ListenPort
	}

	if !*proxyOnly {
		if liveHTTP := instance.Find(nil); liveHTTP != nil {
			fmt.Println(instance.Format(*liveHTTP))
			fmt.Println("To expose this already-running server with Cloudflare Tunnel, re-run with: gemini-hands tunnel start --proxy-only")
			return 0
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	listenHost := "127.0.0.1"
	var handle *tunnel.Handle
	var listenPort int
	var tunnelID string

	if quickMode {
		if strings.TrimSpace(*domainFlag) != "" {
			fmt.Fprintln(os.Stderr, "Warning: --domain requires a Cloudflare Tunnel token; using temporary trycloudflare.com instead.")
		}
		if *proxyOnly {
			listenPort = *portFlag
			if listenPort == 0 && hasCfg && cfg.ListenPort > 0 {
				listenPort = cfg.ListenPort
			}
			if listenPort == 0 {
				listenPort = config.DefaultPort
			}
		} else if *portFlag > 0 {
			listenPort = *portFlag
			if err := tunnel.CheckExactPort(listenHost, listenPort); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		} else {
			preferred := config.DefaultPort
			if hasCfg && cfg.ListenPort > 0 {
				preferred = cfg.ListenPort
			}
			claimed, holder, err := tunnel.ClaimPort(listenHost, preferred)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
			if claimed != preferred {
				extra := ""
				if holder != "" {
					if cfg.Language == "zh" {
						extra = "（" + holder + "）"
					} else {
						extra = " (" + holder + ")"
					}
				}
				fmt.Println(i18n.TLang(cfg.Language, "cli.port_in_use", map[string]any{
					"preferred": preferred, "extra": extra, "port": claimed,
				}))
			}
			listenPort = claimed
		}

		if *quickFlag {
			fmt.Println("Starting temporary trycloudflare.com quick tunnel...")
		} else {
			fmt.Println("No Cloudflare Tunnel token provided; starting temporary trycloudflare.com quick tunnel...")
		}
		handle, err = tunnel.StartQuickTunnelWithOptions(ctx, tunnel.QuickTunnelOptions{
			Port:      listenPort,
			Protocol:  protocol,
			ProxyURL:  proxyURL,
			StatusOut: os.Stdout,
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		tunnelID = "trycloudflare"
	} else {
		fmt.Println("Starting Cloudflare Named Tunnel...")
		handle, err = tunnel.StartNamedTunnel(ctx, tunnel.NamedTunnelOptions{
			Token:           tokenInfo.Token,
			PreferredDomain: prefDomain,
			PreferredPort:   prefPort,
			Protocol:        protocol,
			ProxyURL:        proxyURL,
			StatusOut:       os.Stdout,
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		listenPort = *portFlag
		if listenPort == 0 {
			if binding.Port > 0 {
				listenPort = binding.Port
			} else if handle.TargetPort > 0 {
				listenPort = handle.TargetPort
			} else if hasCfg && cfg.ListenPort > 0 {
				listenPort = cfg.ListenPort
			} else {
				listenPort = config.DefaultPort
			}
		}
		if !*proxyOnly {
			if err := tunnel.CheckExactPort(listenHost, listenPort); err != nil {
				handle.Close()
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
		tunnelID = tokenInfo.TunnelID
	}
	defer handle.Close()

	if handle.Warning != "" {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", handle.Warning)
	}

	publicMCP := strings.TrimRight(handle.URL, "/") + "/mcp"

	if *proxyOnly {
		if !tcpListening(listenHost, listenPort) {
			fmt.Fprintf(os.Stderr, "Warning: nothing is currently listening on %s:%d; Cloudflare requests will return 502 until your local MCP server is started.\n", listenHost, listenPort)
		}
		_ = tunnel.RecordState(tunnel.State{
			Mode:           "proxy-only",
			PID:            os.Getpid(),
			CloudflaredPID: handle.PID(),
			TunnelID:       tunnelID,
			PublicURL:      handle.URL,
			ListenPort:     listenPort,
		})
		defer tunnel.ClearState(false)

		title := "Cloudflare Tunnel Ready (Named Tunnel: " + tunnelID + ")"
		if quickMode {
			title = "Cloudflare Tunnel Ready (trycloudflare — temporary)"
		}
		printTunnelBanner(os.Stdout, title+" [proxy-only]", handle.URL, listenHost, listenPort, true)
		if quickMode {
			fmt.Println("Note:            trycloudflare URL changes every restart; run `gemini-hands tunnel bind --token <KEY>` for a fixed domain.")
		}
		printTunnelNetSummary(protocol, proxyURL)
		fmt.Printf("cloudflared:     %s (%s)\n", handle.Binary.Path, handle.Binary.Source)
		fmt.Printf("Tunnel log:      %s\n", filepath.Join(config.Dir(), "cloudflared.log"))

		select {
		case <-ctx.Done():
			return 0
		case waitErr := <-handle.Done():
			if waitErr != nil && ctx.Err() == nil {
				fmt.Fprintf(os.Stderr, "cloudflared exited unexpectedly: %v (see %s)\n", waitErr, filepath.Join(config.Dir(), "cloudflared.log"))
				return 1
			}
			return 0
		}
	}

	workspace := strings.TrimSpace(*workspaceFlag)
	if workspace == "" {
		workspace = binding.Workspace
	}
	if workspace == "" {
		workspace = cfg.Workspace
	}
	if workspace == "" {
		workspace = "~"
	}
	expandedWS, err := config.ExpandWorkspace(workspace)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	holdMs := *holdFlag
	if holdMs == 0 {
		holdMs = cfg.HoldMs
	}
	if holdMs == 0 {
		holdMs = config.DefaultHold
	}

	bearerToken := strings.TrimSpace(*bearerFlag)
	if bearerToken == "" {
		bearerToken = strings.TrimSpace(os.Getenv("GEMINI_HANDS_BEARER_TOKEN"))
	}
	if bearerToken == "" {
		bearerToken = binding.BearerToken
	}

	owner, _, err := auth.EnsureOwnerToken()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	auditPath := resolveAuditLog(*auditLog, *noAuditLog)
	rt := runtime.New(holdMs, expandedWS)
	if *noSandbox {
		rt.SetSandbox(false)
	}
	if auditPath != "" {
		rt.SetAuditLog(auditPath)
	}

	serveCfg := config.Config{
		Connect:       "cloudflare",
		ListenHost:    listenHost,
		ListenPort:    listenPort,
		PublicBaseURL: handle.URL,
		HoldMs:        holdMs,
		Workspace:     expandedWS,
		Language:      cfg.Language,
	}
	if serveCfg.Language == "" {
		serveCfg.Language = i18n.DefaultLanguage
	}
	if err := instance.Record(serveCfg); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer instance.Clear(false)

	_ = tunnel.RecordState(tunnel.State{
		Mode:           "integrated",
		PID:            os.Getpid(),
		CloudflaredPID: handle.PID(),
		TunnelID:       tunnelID,
		PublicURL:      handle.URL,
		ListenPort:     listenPort,
	})
	defer tunnel.ClearState(false)

	title := "Cloudflare Tunnel Ready (Named Tunnel: " + tunnelID + ")"
	if quickMode {
		title = "Cloudflare Tunnel Ready (trycloudflare — temporary)"
	}
	printTunnelBanner(os.Stdout, title, handle.URL, listenHost, listenPort, false)
	if quickMode {
		fmt.Println("Note:            trycloudflare URL changes every restart; bind a token (`gemini-hands tunnel bind --token <KEY>`) for a fixed domain.")
	}
	printTunnelNetSummary(protocol, proxyURL)
	fmt.Printf("cloudflared:     %s (%s)\n", handle.Binary.Path, handle.Binary.Source)
	fmt.Printf("Tunnel log:      %s\n", filepath.Join(config.Dir(), "cloudflared.log"))
	printPassword()
	if bearerToken != "" {
		fmt.Printf("Static Bearer:   %s (enabled alongside OAuth)\n", tunnel.MaskSecret(bearerToken))
		fmt.Println(formatHTTPStartupWithBearer(rt.Root(), rt.SandboxMode(), auditPath, publicMCP, bearerToken))
	} else {
		fmt.Println(formatHTTPStartupConfig(rt.Root(), rt.SandboxMode(), auditPath, publicMCP))
	}

	handler := server.HandlerWith(rt, server.Options{
		Connect:     "cloudflare",
		PublicBase:  handle.URL,
		ListenHost:  listenHost,
		ListenPort:  listenPort,
		OwnerToken:  owner,
		BearerToken: bearerToken,
		Workspace:   expandedWS,
	})

	serverCtx, cancelServer := context.WithCancel(ctx)
	defer cancelServer()

	tunnelFailed := make(chan error, 1)
	go func() {
		select {
		case waitErr, ok := <-handle.Done():
			if ok && ctx.Err() == nil {
				tunnelFailed <- waitErr
				cancelServer()
			}
		case <-serverCtx.Done():
		}
	}()

	if err := server.Listen(serverCtx, rt, handler, listenHost, listenPort); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	select {
	case waitErr := <-tunnelFailed:
		if waitErr != nil {
			fmt.Fprintf(os.Stderr, "cloudflared exited unexpectedly: %v (see %s)\n", waitErr, filepath.Join(config.Dir(), "cloudflared.log"))
		} else {
			fmt.Fprintf(os.Stderr, "cloudflared exited unexpectedly (see %s)\n", filepath.Join(config.Dir(), "cloudflared.log"))
		}
		return 1
	default:
		return 0
	}
}

func formatHTTPStartupWithBearer(workspace, sandboxMode, auditPath, mcpURL, bearerToken string) string {
	auditLabel := auditPath
	if auditLabel == "" {
		auditLabel = "disabled"
	}
	if sandboxMode == "" {
		sandboxMode = "none"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Workspace: %s\n", workspace)
	fmt.Fprintf(&b, "Sandbox:   %s\n", sandboxMode)
	fmt.Fprintf(&b, "Audit log: %s\n", auditLabel)
	b.WriteString("MCP service config (mcpServers):\n")
	b.WriteString(httpMCPConfigWithBearerJSON(mcpURL, bearerToken))
	return b.String()
}

func runTunnelStatus() int {
	fmt.Printf("Binding file: %s\n", tunnel.BindingPath())
	binding, err := tunnel.LoadBinding()
	if errors.Is(err, tunnel.ErrBindingNotFound) {
		fmt.Println("Binding:      none (run `gemini-hands tunnel bind --token <CF_TUNNEL_TOKEN>`)")
	} else if err != nil {
		fmt.Printf("Binding:      error (%v)\n", err)
	} else {
		fmt.Printf("Provider:     %s\n", binding.Provider)
		fmt.Printf("Tunnel ID:    %s\n", binding.TunnelID)
		fmt.Printf("Token:        %s\n", tunnel.MaskSecret(binding.Token))
		if binding.Domain != "" {
			fmt.Printf("Domain:       %s\n", binding.Domain)
		} else {
			fmt.Println("Domain:       auto-detect on start")
		}
		if binding.Port > 0 {
			fmt.Printf("Local port:   %d\n", binding.Port)
		}
		if binding.Workspace != "" {
			fmt.Printf("Workspace:    %s\n", binding.Workspace)
		}
		protoShown := binding.Protocol
		if envProto := strings.TrimSpace(os.Getenv("GEMINI_HANDS_TUNNEL_PROTOCOL")); envProto != "" {
			protoShown = envProto + " (from GEMINI_HANDS_TUNNEL_PROTOCOL)"
		} else if protoShown == "" {
			protoShown = "auto"
		}
		fmt.Printf("Protocol:     %s\n", protoShown)
		if binding.Proxy != "" {
			fmt.Printf("Proxy:        %s (from binding)\n", tunnel.MaskProxyURL(binding.Proxy))
		} else if envProxy, envName := tunnel.ResolveEnvProxy(); envProxy != "" {
			fmt.Printf("Proxy:        %s (from %s)\n", tunnel.MaskProxyURL(envProxy), envName)
		} else {
			fmt.Println("Proxy:        none")
		}
		if binding.BearerToken != "" {
			fmt.Printf("Bearer token: %s\n", tunnel.MaskSecret(binding.BearerToken))
		} else {
			fmt.Println("Bearer token: not set (OAuth 2.1 + owner password)")
		}
		if binding.UpdatedAt != "" {
			fmt.Printf("Updated at:   %s\n", binding.UpdatedAt)
		}
	}

	fmt.Println()
	if live := tunnel.LiveState(); live != nil {
		fmt.Printf("State:        running (%s, pid=%d, cloudflared=%d)\n", live.Mode, live.PID, live.CloudflaredPID)
		if live.PublicURL != "" {
			if host := publicHostFromURL(live.PublicURL); host != "" {
				fmt.Printf("Public Domain:%s\n", " "+host)
			}
			fmt.Printf("Public MCP:   %s/mcp\n", strings.TrimRight(live.PublicURL, "/"))
		}
		if live.ListenPort > 0 {
			fmt.Printf("Local port:   %d\n", live.ListenPort)
		}
		if live.StartedAt != "" {
			fmt.Printf("Started at:   %s\n", live.StartedAt)
		}
	} else if liveHTTP := instance.Find(nil); liveHTTP != nil {
		fmt.Println(instance.Format(*liveHTTP))
	} else {
		fmt.Println("State:        stopped")
	}

	fmt.Println()
	cf := tunnel.FindCloudflared()
	if cf.Path == "" {
		fmt.Printf("cloudflared:  not installed yet (auto-downloads to %s on start, or run `gemini-hands tunnel install`)\n", tunnel.ManagedCloudflaredPath())
	} else {
		ver := tunnel.CloudflaredVersion(cf.Path)
		if ver == "" {
			ver = "version unknown (bundled binary extracts on first start)"
		}
		fmt.Printf("cloudflared:  %s (source=%s, %s)\n", cf.Path, cf.Source, ver)
	}
	fmt.Printf("Log file:     %s\n", filepath.Join(config.Dir(), "cloudflared.log"))
	return 0
}

func runTunnelStop() int {
	stopped := tunnel.StopRunning()
	if stopped != nil {
		fmt.Printf("Stopped tunnel (mode=%s, pid=%d, cloudflared=%d)\n", stopped.Mode, stopped.PID, stopped.CloudflaredPID)
		return 0
	}
	var cfg *config.Config
	if loaded, err := config.Load(); err == nil {
		cfg = &loaded
	}
	if cfg != nil && cfg.Connect == "cloudflare" {
		if live := instance.Stop(cfg); live != nil {
			fmt.Println(i18n.T("cli.stopped", map[string]any{"pid": live.PID, "host": live.ListenHost, "port": live.ListenPort}))
			return 0
		}
	}
	fmt.Println("No Cloudflare tunnel is currently running.")
	return 0
}

func runTunnelUnbind() int {
	removed, err := tunnel.DeleteBinding()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if !removed {
		fmt.Printf("No tunnel binding found at %s\n", tunnel.BindingPath())
		return 0
	}
	fmt.Printf("Removed tunnel binding %s\n", tunnel.BindingPath())
	return 0
}

func runTunnelInstall(args []string) int {
	fs := flag.NewFlagSet("tunnel install", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	force := fs.Bool("force", false, "Force re-download managed cloudflared binary")
	proxyFlag := fs.String("proxy", "", "Outbound proxy URL for downloading cloudflared")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	proxyURL := strings.TrimSpace(*proxyFlag)
	if proxyURL == "" {
		proxyURL = strings.TrimSpace(os.Getenv("GEMINI_HANDS_TUNNEL_PROXY"))
	}
	if _, err := tunnel.NormalizeProxyURL(proxyURL); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	info, err := tunnel.EnsureCloudflared(ctx, tunnel.EnsureOptions{
		AutoDownload:  true,
		ForceDownload: *force,
		ProxyURL:      proxyURL,
		StatusOut:     os.Stdout,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	ver := tunnel.CloudflaredVersion(info.Path)
	fmt.Printf("cloudflared ready: %s (source=%s)\n", info.Path, info.Source)
	if ver != "" {
		fmt.Printf("version: %s\n", ver)
	}
	return 0
}

func runTunnelURL() int {
	if live := tunnel.LiveState(); live != nil && strings.TrimSpace(live.PublicURL) != "" {
		fmt.Println(strings.TrimRight(live.PublicURL, "/") + "/mcp")
		return 0
	}
	if binding, err := tunnel.LoadBinding(); err == nil && strings.TrimSpace(binding.Domain) != "" {
		fmt.Println(strings.TrimRight(binding.Domain, "/") + "/mcp")
		fmt.Fprintln(os.Stderr, "Tunnel is not running yet; start with: gemini-hands tunnel start")
		return 0
	}
	fmt.Fprintln(os.Stderr, "No active tunnel URL yet. Start one with: gemini-hands tunnel start")
	return 1
}

func publicHostFromURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func printTunnelBanner(w io.Writer, title, publicURL, listenHost string, listenPort int, proxyOnly bool) {
	origin := strings.TrimRight(strings.TrimSpace(publicURL), "/")
	host := publicHostFromURL(origin)
	fmt.Fprintln(w, "================================================================")
	fmt.Fprintln(w, title)
	if host != "" {
		fmt.Fprintf(w, "Public Domain:   %s\n", host)
	}
	if origin != "" {
		fmt.Fprintf(w, "Public Origin:   %s\n", origin)
		fmt.Fprintf(w, "Public MCP URL:  %s/mcp\n", origin)
		if !proxyOnly {
			fmt.Fprintf(w, "Web Console:     %s/web\n", origin)
		}
	}
	if proxyOnly {
		fmt.Fprintf(w, "Forwarding to:   http://%s:%d\n", listenHost, listenPort)
	} else {
		fmt.Fprintf(w, "Local HTTP:      http://%s:%d/mcp\n", listenHost, listenPort)
	}
	fmt.Fprintln(w, "================================================================")
}

func printTunnelNetSummary(protocol, explicitProxy string) {
	shownProto := protocol
	if shownProto == "" {
		shownProto = "auto"
	}
	fmt.Printf("Protocol:        %s\n", shownProto)
	if explicitProxy != "" {
		fmt.Printf("Proxy:           %s\n", tunnel.MaskProxyURL(explicitProxy))
		return
	}
	if envProxy, envName := tunnel.ResolveEnvProxy(); envProxy != "" {
		fmt.Printf("Proxy:           %s (from %s)\n", tunnel.MaskProxyURL(envProxy), envName)
	}
}

func tcpListening(host string, port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", host, port), 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
