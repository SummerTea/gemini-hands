package doctor

import (
	stderrors "errors"
	"fmt"
	"strings"

	"github.com/luckfu/gemini-hands/native/internal/config"
	"github.com/luckfu/gemini-hands/native/internal/i18n"
	"github.com/luckfu/gemini-hands/native/internal/instance"
	"github.com/luckfu/gemini-hands/native/internal/setup"
	"github.com/luckfu/gemini-hands/native/internal/tunnel"
)

// Report matches `gemini-hands doctor`.
func Report() (int, string) {
	cfg, err := config.Load()
	if err != nil {
		return 1, err.Error()
	}
	i18n.ApplyConfig(cfg.Language)
	endpoint := config.ResolveEndpoint(cfg)
	lines := []string{
		i18n.T("doctor.connect", map[string]any{"connect": endpoint.Connect}),
	}
	lines = append(lines, setup.ClientLines(cfg)...)
	lines = append(lines,
		i18n.T("doctor.stdio", nil),
		"  gemini-hands stdio",
		i18n.T("doctor.change", nil),
		i18n.T("doctor.password", nil),
	)
	if live := instance.Find(&cfg); live != nil {
		lines = append(lines, "", instance.Format(*live))
	}
	notes, errors := checks(endpoint)
	if len(notes)+len(errors) > 0 {
		lines = append(lines, "")
		lines = append(lines, notes...)
		lines = append(lines, errors...)
	}
	code := 0
	if len(errors) > 0 {
		code = 1
	}
	return code, strings.Join(lines, "\n")
}

func checks(endpoint config.Endpoint) (notes, errors []string) {
	switch endpoint.Connect {
	case "tailscale":
		if tunnel.FindTailscale() == "" {
			return nil, []string{i18n.T("doctor.missing_tailscale", map[string]any{"install": i18n.T("install.tailscale", nil)})}
		}
		notes = []string{i18n.T("doctor.funnel_auto", nil)}
		if found := setup.DetectPublicURL("tailscale"); found != "" {
			notes = append(notes, i18n.T("doctor.funnel_current", map[string]any{"url": found}))
		} else {
			notes = append(notes, i18n.T("doctor.funnel_none", nil))
		}
	case "cloudflare":
		binding, bindErr := tunnel.LoadBinding()
		cf := tunnel.FindCloudflared()
		if bindErr == nil && binding.Token != "" {
			domain := binding.Domain
			if domain == "" {
				domain = "(auto-detect on start)"
			}
			notes = append(notes, fmt.Sprintf("Bound Cloudflare Tunnel: %s (%s)", binding.TunnelID, domain))
			if cf.Path != "" {
				notes = append(notes, fmt.Sprintf("cloudflared: %s (%s)", cf.Path, cf.Source))
			} else {
				notes = append(notes, fmt.Sprintf("cloudflared: auto-downloads to %s on start (or `gemini-hands tunnel install`)", tunnel.ManagedCloudflaredPath()))
			}
			return notes, nil
		}
		if bindErr != nil && !stderrors.Is(bindErr, tunnel.ErrBindingNotFound) {
			return nil, []string{bindErr.Error()}
		}
		if endpoint.PublicBaseURL != "" && !strings.Contains(endpoint.PublicBaseURL, "trycloudflare.com") {
			return []string{i18n.T("doctor.named_host", nil)}, nil
		}
		notes = []string{i18n.T("doctor.trycloudflare", nil)}
		if cf.Path != "" {
			notes = append(notes, fmt.Sprintf("cloudflared: %s (%s)", cf.Path, cf.Source))
		} else {
			notes = append(notes, fmt.Sprintf("cloudflared: not installed yet (auto-downloads to %s on start, or run `gemini-hands tunnel install`)", tunnel.ManagedCloudflaredPath()))
		}
	case "public":
		notes = []string{i18n.T("doctor.public", map[string]any{"host": endpoint.ListenHost, "port": endpoint.ListenPort})}
	}
	return notes, errors
}
