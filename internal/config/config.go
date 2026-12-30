package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/PiDmitrius/klax/internal/durable"
)

// UserIdentity maps platform-specific IDs to a canonical user.
// Sessions in DMs are shared across platforms for the same user.
type UserIdentity struct {
	ID          string `json:"id"`                 // canonical user ID (e.g. "alice")
	TelegramID  int64  `json:"tg_id,omitempty"`    // Telegram user ID
	MaxID       int64  `json:"mx_id,omitempty"`    // MAX user ID
	VKID        int64  `json:"vk_id,omitempty"`    // VK user ID
	YmLogin     string `json:"ym_login,omitempty"` // Yandex Messenger login (e.g. "vasya@example.org")
	UIReadToken string `json:"ui_read_token,omitempty"`
	UIToken     string `json:"ui_token,omitempty"` // bearer token authenticating as this user in the web UI
	CWD         string `json:"cwd,omitempty"`      // default working directory for this user's new DM/UI sessions
}

// AuditHookConfig is one synchronous audit boundary executable. Command is
// executed directly (never through a shell) and receives one JSON event on stdin.
type AuditHookConfig struct {
	Command []string `json:"command"`
}

type AuditConfig struct {
	Turn *AuditTurnConfig `json:"turn,omitempty"`
}

type AuditTurnConfig struct {
	Start  *AuditHookConfig `json:"start,omitempty"`
	Finish *AuditHookConfig `json:"finish,omitempty"`
}

// Config is stored at ~/.config/klax/config.json
type Config struct {
	TelegramToken string  `json:"tg_token"`
	AllowedUsers  []int64 `json:"tg_allowed_users"` // Telegram user IDs
	DefaultCWD    string  `json:"default_cwd"`
	SourceDir     string  `json:"source_dir"` // path to klax source for local builds

	DefaultBackend string `json:"default_backend"` // "claude" (default) or "codex"

	MaxToken        string  `json:"mx_token"`
	MaxAllowedUsers []int64 `json:"mx_allowed_users"` // MAX user IDs

	VKToken        string `json:"vk_token"`
	VKAllowedUsers []int  `json:"vk_allowed_users"` // VK user IDs

	YmToken        string   `json:"ym_token"`
	YmAllowedUsers []string `json:"ym_allowed_users"` // Yandex Messenger logins (e.g. "vasya@example.org")

	Users              []UserIdentity `json:"users"`               // cross-platform identity mapping
	DisabledTransports []string       `json:"disabled_transports"` // transports disabled via /transports off
	GroupChats         []GroupChat    `json:"group_chats"`         // chats with group mode enabled

	// TelegramRich renders Telegram replies as Rich Messages (sendRichMessage /
	// editMessageText with rich_message) instead of legacy parse_mode=HTML.
	// Global, toggled via /rich on|off. Telegram only; MAX/VK stay legacy.
	TelegramRich bool `json:"tg_rich,omitempty"`

	// UIListen is the address the web UI server binds to (e.g. "127.0.0.1:8799").
	// Empty disables the UI. Access uses the user's management or viewing token.
	UIListen string `json:"ui_listen,omitempty"`

	// UITitle is the product name shown in the web UI (browser tab title and the
	// login screen heading). Empty falls back to "klax".
	UITitle string `json:"ui_title,omitempty"`

	// Audit, when configured, observes the two synchronous turn boundaries.
	// Start failure blocks backend execution; finish failure is a durable warning.
	Audit *AuditConfig `json:"audit,omitempty"`
}

// GroupChat stores group mode settings for a chat.
type GroupChat struct {
	ID      string `json:"id"`                // chat ID (e.g. "tg:-100123456")
	CWD     string `json:"cwd"`               // working directory for the group
	Verbose *bool  `json:"verbose,omitempty"` // nil = on, for backward-compatible progress output
}

// DirectChats lists the user's direct chats in the messengers, as chat ids with their prefixes.
func (u UserIdentity) DirectChats() []string {
	var chats []string
	if u.TelegramID != 0 {
		chats = append(chats, fmt.Sprintf("tg:%d", u.TelegramID))
	}
	if u.MaxID != 0 {
		chats = append(chats, fmt.Sprintf("mx:%d", u.MaxID))
	}
	if u.VKID != 0 {
		chats = append(chats, fmt.Sprintf("vk:%d", u.VKID))
	}
	if u.YmLogin != "" {
		chats = append(chats, "ym:"+u.YmLogin)
	}
	return chats
}

// AllowedChats lists the direct chats of everyone allowed to use klax, messenger by messenger.
func (c *Config) AllowedChats() []string {
	var chats []string
	for _, id := range c.AllowedUsers {
		chats = append(chats, UserIdentity{TelegramID: id}.DirectChats()...)
	}
	for _, id := range c.MaxAllowedUsers {
		chats = append(chats, UserIdentity{MaxID: id}.DirectChats()...)
	}
	for _, id := range c.VKAllowedUsers {
		chats = append(chats, UserIdentity{VKID: int64(id)}.DirectChats()...)
	}
	for _, login := range c.YmAllowedUsers {
		chats = append(chats, UserIdentity{YmLogin: login}.DirectChats()...)
	}
	return chats
}

// GetDefaultBackend returns the default backend name.
func (c *Config) GetDefaultBackend() string {
	if c.DefaultBackend != "" {
		return c.DefaultBackend
	}
	return "claude"
}

// GetUITitle returns the web UI product name, defaulting to "klax".
func (c *Config) GetUITitle() string {
	if c.UITitle != "" {
		return c.UITitle
	}
	return "klax"
}

func Dir() string {
	if d := os.Getenv("KLAX_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "klax")
}

func Load() (*Config, error) {
	path := filepath.Join(Dir(), "config.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	return normalize(&c), nil
}

func Save(c *Config) error {
	data, err := json.MarshalIndent(normalize(c), "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(Dir(), "config.json")
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target // a linked config stays a link
	}
	return durable.WriteFile(path, data, 0600)
}

func normalize(c *Config) *Config {
	if c == nil {
		c = &Config{}
	}
	if c.DefaultBackend == "" {
		c.DefaultBackend = "claude"
	}
	if c.AllowedUsers == nil {
		c.AllowedUsers = []int64{}
	}
	if c.MaxAllowedUsers == nil {
		c.MaxAllowedUsers = []int64{}
	}
	if c.VKAllowedUsers == nil {
		c.VKAllowedUsers = []int{}
	}
	if c.YmAllowedUsers == nil {
		c.YmAllowedUsers = []string{}
	}
	if c.Users == nil {
		c.Users = []UserIdentity{}
	}
	if c.DisabledTransports == nil {
		c.DisabledTransports = []string{}
	}
	if c.GroupChats == nil {
		c.GroupChats = []GroupChat{}
	}
	return c
}
