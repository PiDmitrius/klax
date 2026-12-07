package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/PiDmitrius/klax/internal/fmtutil"
	"github.com/PiDmitrius/klax/internal/timing"
)

type claudeUsageWindow struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    string  `json:"resets_at"`
}

type claudeUsageResp struct {
	FiveHour *claudeUsageWindow `json:"five_hour"`
	SevenDay *claudeUsageWindow `json:"seven_day"`
}

func fetchClaudeUsage() (*claudeUsageResp, error) {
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

	var u claudeUsageResp
	if err := getUsageJSON(req, "OAuth токен просрочен — запусти claude CLI чтобы рефрешнуть", &u); err != nil {
		return nil, err
	}
	return &u, nil
}

type codexUsageWindow struct {
	UsedPercent        float64 `json:"used_percent"`
	LimitWindowSeconds int64   `json:"limit_window_seconds"`
	ResetAt            int64   `json:"reset_at"`
}

type codexRateLimit struct {
	Primary   *codexUsageWindow `json:"primary_window"`
	Secondary *codexUsageWindow `json:"secondary_window"`
}

type codexUsageResp struct {
	RateLimit  *codexRateLimit `json:"rate_limit"`
	Additional []struct {
		LimitName      string          `json:"limit_name"`
		MeteredFeature string          `json:"metered_feature"`
		RateLimit      *codexRateLimit `json:"rate_limit"`
	} `json:"additional_rate_limits"`
}

func fetchCodexUsage() (*codexUsageResp, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(home, ".codex", "auth.json"))
	if err != nil {
		return nil, fmt.Errorf("read credentials: %w", err)
	}
	var auth struct {
		Tokens struct {
			AccessToken string `json:"access_token"`
			AccountID   string `json:"account_id"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(data, &auth); err != nil {
		return nil, fmt.Errorf("parse credentials: %w", err)
	}
	if auth.Tokens.AccessToken == "" {
		return nil, errors.New("токен ChatGPT не найден — авторизуйся в codex CLI через ChatGPT")
	}

	req, err := http.NewRequest(http.MethodGet, "https://chatgpt.com/backend-api/wham/usage", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+auth.Tokens.AccessToken)
	if auth.Tokens.AccountID != "" {
		req.Header.Set("ChatGPT-Account-Id", auth.Tokens.AccountID)
	}

	var u codexUsageResp
	if err := getUsageJSON(req, "токен ChatGPT просрочен — запусти codex CLI чтобы обновить", &u); err != nil {
		return nil, err
	}
	return &u, nil
}

func getUsageJSON(req *http.Request, unauthorized string, out any) error {
	client := &http.Client{Timeout: timing.RequestTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return errors.New(unauthorized)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("parse response: %w", err)
	}
	return nil
}

// formatUsageLine renders one limit window; a zero reset omits the countdown.
func formatUsageLine(label string, pct float64, reset time.Time, now time.Time) string {
	line := fmt.Sprintf("%s: <b>%d%%</b>", label, int(pct))
	if in := reset.Sub(now); !reset.IsZero() && in > 0 {
		line += fmt.Sprintf(" (сброс через <b>%s</b>)", fmtutil.Duration(in))
	}
	return line
}

func formatClaudeWindow(label string, w *claudeUsageWindow, now time.Time) string {
	if w == nil {
		return fmt.Sprintf("%s: —", label)
	}
	t, _ := time.Parse(time.RFC3339Nano, w.ResetsAt)
	return formatUsageLine(label, w.Utilization, t, now)
}

func formatClaudeUsage(u *claudeUsageResp, now time.Time) string {
	var lines []string
	lines = append(lines, "📊 Usage (Claude)")
	lines = append(lines, formatClaudeWindow("⏱ 5ч", u.FiveHour, now))
	lines = append(lines, formatClaudeWindow("📅 7д", u.SevenDay, now))
	return strings.Join(lines, "\n")
}

// codexWindowLines labels windows by limit_window_seconds: the response
// places them by position, and a plan with only a weekly limit returns it as
// primary_window.
func codexWindowLines(rl *codexRateLimit, now time.Time) []string {
	if rl == nil {
		return nil
	}
	var lines []string
	for _, w := range []*codexUsageWindow{rl.Primary, rl.Secondary} {
		if w == nil {
			continue
		}
		var label string
		switch w.LimitWindowSeconds {
		case 5 * 3600:
			label = "⏱ 5ч"
		case 7 * 24 * 3600:
			label = "📅 7д"
		default:
			label = "⏱ " + fmtutil.Duration(time.Duration(w.LimitWindowSeconds)*time.Second)
		}
		var reset time.Time
		if w.ResetAt > 0 {
			reset = time.Unix(w.ResetAt, 0)
		}
		lines = append(lines, formatUsageLine(label, w.UsedPercent, reset, now))
	}
	return lines
}

func formatCodexUsage(u *codexUsageResp, now time.Time) string {
	lines := []string{"📊 Usage (Codex)"}
	windows := codexWindowLines(u.RateLimit, now)
	if len(windows) == 0 {
		windows = []string{"Лимиты: —"}
	}
	lines = append(lines, windows...)
	for _, a := range u.Additional {
		extra := codexWindowLines(a.RateLimit, now)
		if len(extra) == 0 {
			continue
		}
		name := a.LimitName
		if name == "" {
			name = a.MeteredFeature
		}
		lines = append(lines, "", html.EscapeString(name))
		lines = append(lines, extra...)
	}
	return strings.Join(lines, "\n")
}

func (d *daemon) handleUsage(chatID, msgID, sk string) {
	sess := d.store.Active(sk)
	if sess == nil {
		d.sendMessage(chatID, msgID, "Нет активной сессии")
		return
	}
	backend := effectiveBackendName(d.cfg, d.scopeDefaults(sk), sess)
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
		var text string
		var fetchErr error
		if backend == "codex" {
			var u *codexUsageResp
			if u, fetchErr = fetchCodexUsage(); fetchErr == nil {
				text = formatCodexUsage(u, time.Now())
			}
		} else {
			var u *claudeUsageResp
			if u, fetchErr = fetchClaudeUsage(); fetchErr == nil {
				text = formatClaudeUsage(u, time.Now())
			}
		}
		if fetchErr != nil {
			text = fmt.Sprintf("❌ %v", fetchErr)
		}
		_, _ = d.syncMessageChain(ctx, chatID, msgID, chain, text, fmtStr)
	}()
}
