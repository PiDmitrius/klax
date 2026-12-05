package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/PiDmitrius/klax/internal/fmtutil"
	"github.com/PiDmitrius/klax/internal/timing"
)

type usageWindow struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    string  `json:"resets_at"`
}

type usageResp struct {
	FiveHour *usageWindow `json:"five_hour"`
	SevenDay *usageWindow `json:"seven_day"`
}

func fetchClaudeUsage() (*usageResp, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(home, ".claude", ".credentials.json"))
	if err != nil {
		return nil, fmt.Errorf("read credentials: %w", err)
	}
	var creds struct {
		ClaudeAiOauth struct {
			AccessToken string `json:"accessToken"`
		} `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(data, &creds); err != nil {
		return nil, fmt.Errorf("parse credentials: %w", err)
	}
	token := creds.ClaudeAiOauth.AccessToken
	if token == "" {
		return nil, errors.New("OAuth токен не найден — авторизуйся в claude CLI")
	}

	req, err := http.NewRequest(http.MethodGet, "https://api.anthropic.com/api/oauth/usage", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")

	client := &http.Client{Timeout: timing.RequestTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, errors.New("OAuth токен просрочен — запусти claude CLI чтобы рефрешнуть")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var u usageResp
	if err := json.NewDecoder(resp.Body).Decode(&u); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}
	return &u, nil
}

func formatUsageWindow(label string, w *usageWindow) string {
	if w == nil {
		return fmt.Sprintf("%s: —", label)
	}
	pct := int(w.Utilization)
	t, err := time.Parse(time.RFC3339Nano, w.ResetsAt)
	if err != nil {
		return fmt.Sprintf("%s: <b>%d%%</b>", label, pct)
	}
	in := time.Until(t)
	if in <= 0 {
		return fmt.Sprintf("%s: <b>%d%%</b>", label, pct)
	}
	return fmt.Sprintf("%s: <b>%d%%</b> (сброс через <b>%s</b>)", label, pct, fmtutil.Duration(in))
}

func formatUsage(name string, u *usageResp) string {
	var lines []string
	lines = append(lines, "📊 Usage ("+name+")")
	lines = append(lines, formatUsageWindow("⏱ 5ч", u.FiveHour))
	lines = append(lines, formatUsageWindow("📅 7д", u.SevenDay))
	return strings.Join(lines, "\n")
}

func fetchCodexUsage() (*usageResp, error) {
	path := os.Getenv("CODEX_AUTH_FILE")
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(home, ".codex", "auth.json")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read codex auth: %w", err)
	}
	var auth struct {
		Tokens struct {
			AccessToken string `json:"access_token"`
			AccountID   string `json:"account_id"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(data, &auth); err != nil {
		return nil, fmt.Errorf("parse codex auth: %w", err)
	}
	if auth.Tokens.AccessToken == "" || auth.Tokens.AccountID == "" {
		return nil, errors.New("токен Codex не найден — авторизуйся в codex CLI")
	}

	req, err := http.NewRequest(http.MethodGet, "https://chatgpt.com/backend-api/wham/usage", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+auth.Tokens.AccessToken)
	req.Header.Set("ChatGPT-Account-Id", auth.Tokens.AccountID)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "codex-cli")

	client := &http.Client{Timeout: timing.RequestTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, errors.New("токен Codex просрочен — запусти codex CLI чтобы рефрешнуть")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	type window struct {
		UsedPercent float64 `json:"used_percent"`
		ResetAt     int64   `json:"reset_at"`
	}
	var r struct {
		RateLimit struct {
			PrimaryWindow   *window `json:"primary_window"`
			SecondaryWindow *window `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}
	var u usageResp
	if w := r.RateLimit.PrimaryWindow; w != nil {
		u.FiveHour = &usageWindow{Utilization: w.UsedPercent, ResetsAt: time.Unix(w.ResetAt, 0).Format(time.RFC3339)}
	}
	if w := r.RateLimit.SecondaryWindow; w != nil {
		u.SevenDay = &usageWindow{Utilization: w.UsedPercent, ResetsAt: time.Unix(w.ResetAt, 0).Format(time.RFC3339)}
	}
	return &u, nil
}

func (d *daemon) handleUsage(chatID, msgID, sk string) {
	sess := d.store.Active(sk)
	if sess == nil {
		d.sendMessage(chatID, msgID, "Нет активной сессии")
		return
	}
	backend := effectiveBackendName(d.cfg, d.scopeDefaults(sk), sess)
	var name string
	var fetch func() (*usageResp, error)
	switch backend {
	case "claude":
		name, fetch = "Claude", fetchClaudeUsage
	case "codex":
		name, fetch = "Codex", fetchCodexUsage
	default:
		d.sendMessage(chatID, msgID, "/usage доступна только для backend claude и codex.")
		return
	}
	go func() {
		t, _, fmtStr := d.transportFor(chatID)
		if t == nil {
			return
		}
		ctx, cancel := withDeliveryTimeout(context.Background())
		defer cancel()
		chain, err := d.syncMessageChain(ctx, chatID, msgID, nil, "...", fmtStr)
		if err != nil {
			return
		}
		u, fetchErr := fetch()
		if fetchErr != nil {
			_, _ = d.syncMessageChain(ctx, chatID, msgID, chain, fmt.Sprintf("❌ %v", fetchErr), fmtStr)
			return
		}
		_, _ = d.syncMessageChain(ctx, chatID, msgID, chain, formatUsage(name, u), fmtStr)
	}()
}
