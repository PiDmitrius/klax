package main

import (
	"fmt"
	"html"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/PiDmitrius/klax/internal/config"
	"github.com/PiDmitrius/klax/internal/pathutil"
	"github.com/PiDmitrius/klax/internal/session"
	"github.com/PiDmitrius/klax/internal/ym"
)

// groupMode is how klax works in a group chat: while it is on, anyone who calls klax by name is
// answered.
type groupMode struct {
	cwd     string
	verbose bool // progress is shown
}

// group returns the chat's group mode and whether it is on. Groups are listed in the config; a YM
// thread, which appears by itself, keeps the mode with its sessions.
func (d *daemon) group(chatID string) (groupMode, bool) {
	if isYMThreadChatID(chatID) {
		return threadGroup(d.store.ScopeDefaults(d.sessionKey(chatID)))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return listedGroup(d.groupChats, chatID)
}

func threadGroup(def *session.ScopeDefaults) (groupMode, bool) {
	return groupMode{cwd: def.CWD, verbose: def.GroupVerbose == nil || *def.GroupVerbose}, def.GroupMode != nil && *def.GroupMode
}

func listedGroup(groups map[string]groupMode, chatID string) (groupMode, bool) {
	g, on := groups[chatID]
	if !on {
		g.verbose = true
	}
	return g, on
}

// changeGroup changes the group mode of `target` for a command given in chatID and reports whether it
// was saved. Nothing changes otherwise, and the chat is told.
func (d *daemon) changeGroup(chatID, msgID, target string, change func(g *groupMode, on *bool)) bool {
	err := d.saveGroup(target, change)
	if err != nil {
		log.Printf("save group mode (%s): %v", target, err)
		d.sendMessage(chatID, msgID, saveFailedText)
	}
	return err == nil
}

func (d *daemon) saveGroup(chatID string, change func(g *groupMode, on *bool)) error {
	if isYMThreadChatID(chatID) {
		return d.store.UpdateScopeDefaults(d.sessionKey(chatID), func(def *session.ScopeDefaults) {
			g, on := threadGroup(def)
			change(&g, &on)
			def.CWD, def.GroupVerbose, def.GroupMode = g.cwd, &g.verbose, &on
		})
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	groups, was := maps.Clone(d.groupChats), d.cfg.GroupChats
	g, on := listedGroup(groups, chatID)
	change(&g, &on)
	if on {
		groups[chatID] = g
	} else {
		delete(groups, chatID)
	}
	d.cfg.GroupChats = nil
	for _, id := range slices.Sorted(maps.Keys(groups)) {
		gc := config.GroupChat{ID: id, CWD: groups[id].cwd}
		if !groups[id].verbose {
			gc.Verbose = new(bool)
		}
		d.cfg.GroupChats = append(d.cfg.GroupChats, gc)
	}
	if err := config.Save(d.cfg); err != nil {
		d.cfg.GroupChats = was
		return err
	}
	d.groupChats = groups
	return nil
}

// isGroupChat returns true if the chat has group mode enabled.
func (d *daemon) isGroupChat(chatID string) bool {
	_, on := d.group(chatID)
	return on
}

func (d *daemon) chatVerboseEnabled(chatID string) bool {
	if !isGroupChatID(chatID) {
		return true
	}
	g, _ := d.group(chatID)
	return g.verbose
}

func (d *daemon) groupAttachmentMode(chatID string) string {
	if !isGroupChatID(chatID) {
		return "on"
	}
	switch mode := d.store.ScopeDefaults(d.sessionKey(chatID)).GroupAttachmentMode; mode {
	case "off", "on", "any":
		return mode
	}
	return "on"
}

func isYMThreadChatID(chatID string) bool {
	return strings.HasPrefix(chatID, "ym:") && ym.IsThread(strings.TrimPrefix(chatID, "ym:"))
}

// isGroupChatID returns true if the chatID refers to a group (not a DM).
// TG: negative chat ID. MAX: negative chat ID. VK: peer_id >= 2000000000.
// ym: chat_id ("0/0/<guid>") vs. login ("user@domain") — see ym.IsGroup.
func isGroupChatID(chatID string) bool {
	idx := strings.Index(chatID, ":")
	if idx == -1 {
		return false
	}
	prefix := chatID[:idx]
	raw := chatID[idx+1:]
	switch prefix {
	case "vk":
		if id, err := strconv.Atoi(raw); err == nil {
			return id >= 2000000000
		}
		return false
	case "ym":
		return ym.IsGroup(raw)
	default:
		return len(raw) > 0 && raw[0] == '-'
	}
}

// groupsText lists the groups of the config.
func (d *daemon) groupsText() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.groupChats) == 0 {
		return "Нет активных групп."
	}
	var sb strings.Builder
	sb.WriteString("Группы:\n")
	for _, id := range slices.Sorted(maps.Keys(d.groupChats)) {
		g, verbose := d.groupChats[id], "on"
		if !g.verbose {
			verbose = "off"
		}
		fmt.Fprintf(&sb, "- <code>%s</code>\n  📂 <code>%s</code>\n  🗣 verbose: <code>%s</code>\n", html.EscapeString(id), html.EscapeString(pathutil.TildePathsInText(g.cwd)), verbose)
	}
	return sb.String()
}

// groupPrompt is the single group-trigger policy. An explicit trigger always
// wins; with /attachments any, carrying a file supplies it implicitly.
func (d *daemon) groupPrompt(chatID, text string, hasAttachment bool) (prompt string, content, accepted bool) {
	if addressed, content := readGroupTrigger(text); addressed {
		return text, content, true
	}
	if hasAttachment && d.groupAttachmentMode(chatID) == "any" {
		prompt = strings.TrimSpace(text)
		return prompt, prompt != "", true
	}
	return "", false, false
}

// groupAttachmentsBlocked is the single off-mode policy. Ambient group files
// are ignored silently; an explicitly addressed file can receive a rejection.
func (d *daemon) groupAttachmentsBlocked(chatID, text string, hasAttachment bool) (blocked, addressed bool) {
	if !hasAttachment || d.groupAttachmentMode(chatID) != "off" {
		return false, false
	}
	addressed = hasGroupTrigger(text)
	return true, addressed
}

// isGroupCommand checks if text starts with a command allowed for non-admin group members.
func isGroupCommand(text string) bool {
	cmd := strings.Fields(text)[0]
	if at := strings.Index(cmd, "@"); at != -1 {
		cmd = cmd[:at]
	}
	switch cmd {
	case "/status", "/?", "/sessions", "/session", "/s", "/new", "/name",
		"/settings", "/setting", "/backend", "/model", "/models", "/m",
		"/think", "/thinking", "/t", "/abort", "/help", "/h", "/start":
		return true
	}
	// Clickable shortcuts from menus (/s5, /backend_codex).
	if hasNumericSuffixCommand(cmd, "/s") {
		return true
	}
	if strings.HasPrefix(cmd, "/backend_") && len(cmd) > len("/backend_") {
		return true
	}
	return false
}

var reUnsafeDirChar = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// sanitizeDirName turns an arbitrary chatID into a safe, single flat
// filesystem directory-name component: every character outside
// [a-zA-Z0-9_-] becomes "_". A whitelist, not a blacklist of specific chars
// (":", "/", "..", ...) — some transport's chat ids aren't just
// colon-separated (ym's group/channel chat_id looks like "0/0/<guid>"), and a
// blacklist would need to keep chasing every new transport's id shape.
// Without this, filepath.Join treats an embedded "/" as a real path
// separator and silently creates nested directories instead of one.
func sanitizeDirName(s string) string {
	return reUnsafeDirChar.ReplaceAllString(s, "_")
}

// sessionCWD returns the effective working directory for a chat session.
// Group chats always use a dedicated group directory regardless of whether
// group mode is enabled; /groups on/off only changes access policy.
func (d *daemon) sessionCWD(chatID string) string {
	if isGroupChatID(chatID) {
		if g, on := d.group(chatID); on && g.cwd != "" {
			return g.cwd
		}
		base := d.cfg.DefaultCWD
		if base == "" {
			base, _ = os.UserHomeDir()
		}
		dirName := sanitizeDirName(chatID)
		cwd := filepath.Join(base, "groups", dirName)
		if err := os.MkdirAll(cwd, 0755); err != nil {
			log.Printf("group cwd mkdir failed for %s: %v", chatID, err)
			return ""
		}
		return cwd
	}
	return ""
}
