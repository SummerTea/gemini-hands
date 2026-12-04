package tunnel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/luckfu/gemini-hands/native/internal/config"
	"github.com/luckfu/gemini-hands/native/internal/instance"
)

// State tracks an active `gemini-hands tunnel` process (integrated or proxy-only).
type State struct {
	Mode           string `json:"mode"`
	PID            int    `json:"pid"`
	CloudflaredPID int    `json:"cloudflaredPid"`
	TunnelID       string `json:"tunnelId,omitempty"`
	PublicURL      string `json:"publicUrl,omitempty"`
	ListenPort     int    `json:"listenPort,omitempty"`
	StartedAt      string `json:"startedAt"`
}

// StatePath returns ~/.gemini-hands/tunnel-state.json.
func StatePath() string {
	return filepath.Join(config.Dir(), "tunnel-state.json")
}

// RecordState writes tunnel-state.json atomically with mode 0600.
func RecordState(s State) error {
	if s.StartedAt == "" {
		s.StartedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	path := StatePath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// LoadState reads tunnel-state.json if present and valid.
func LoadState() *State {
	data, err := os.ReadFile(StatePath())
	if err != nil {
		return nil
	}
	var s State
	if json.Unmarshal(data, &s) != nil || s.PID <= 0 {
		return nil
	}
	return &s
}

// ClearState removes tunnel-state.json when owned by this process or when force is true.
func ClearState(force bool) {
	s := LoadState()
	if s == nil {
		if force {
			_ = os.Remove(StatePath())
		}
		return
	}
	if !force && s.PID != os.Getpid() {
		return
	}
	_ = os.Remove(StatePath())
}

// LiveState returns the active State if its process is still alive, clearing stale files otherwise.
func LiveState() *State {
	s := LoadState()
	if s == nil {
		return nil
	}
	if instance.Alive(s.PID) || (s.CloudflaredPID > 0 && instance.Alive(s.CloudflaredPID)) {
		return s
	}
	ClearState(true)
	return nil
}

// StopRunning stops any active tunnel process recorded in tunnel-state.json.
func StopRunning() *State {
	s := LiveState()
	if s == nil {
		return nil
	}
	me := os.Getpid()
	if s.PID > 0 && s.PID != me && instance.Alive(s.PID) {
		instance.Terminate(s.PID)
	}
	if s.CloudflaredPID > 0 && s.CloudflaredPID != me && instance.Alive(s.CloudflaredPID) {
		instance.Terminate(s.CloudflaredPID)
	}
	ClearState(true)
	instance.Clear(true)
	return s
}
