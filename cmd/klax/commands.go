package main

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"github.com/PiDmitrius/klax/internal/config"
	"github.com/PiDmitrius/klax/internal/pathutil"
	"github.com/PiDmitrius/klax/internal/session"
	"github.com/PiDmitrius/klax/internal/tg"
)

var tgMenuCommands = []tg.BotCommand{
	{Command: "status", Description: "Статус"},
	{Command: "sessions", Description: "Сессии"},
	{Command: "new", Description: "Новая сессия"},
	{Command: "settings", Description: "Настройки"},
	{Command: "abort", Description: "Прервать"},
}

var transportOrder = []string{"tg", "mx", "vk", "ym"}

// sessionBusyText is shown when a setting that feeds into RunOptions is
// changed while the session has work in flight. The current run captured the
// old values; mutating the record now would only confuse future messages and
// risk producing the kind of backend/ID mismatch this gating exists to
// prevent.
const sessionBusyText = "⏳ Сессия занята: настройки нельзя менять до завершения. Дождись окончания или /abort."
const noActiveSessionMessagesText = "Нет активных сообщений в сессии."
const abortReplyText = "❌ Прерваны все сообщения в сессии."

// normalizeCommand turns a menu shortcut into the command it stands for. One that only a shortcut
// can give has a space in its name, so it cannot be typed.
func normalizeCommand(cmd string, args []string) (string, []string) {
	switch {
	case strings.HasPrefix(cmd, "/backend_") && len(cmd) > len("/backend_"):
		return "/backend", append([]string{cmd[len("/backend_"):]}, args...)
	case strings.HasPrefix(cmd, "/groups_") && len(cmd) > len("/groups_"):
		return "/groups", append([]string{cmd[len("/groups_"):]}, args...)
	case strings.HasPrefix(cmd, "/group_") && len(cmd) > len("/group_"):
		return "/groups", append([]string{cmd[len("/group_"):]}, args...)
	case strings.HasPrefix(cmd, "/verbose_") && len(cmd) > len("/verbose_"):
		return "/verbose", append([]string{cmd[len("/verbose_"):]}, args...)
	case strings.HasPrefix(cmd, "/attachments_") && len(cmd) > len("/attachments_"):
		return "/attachments", append([]string{cmd[len("/attachments_"):]}, args...)
	case cmd == "/m_update" || cmd == "/t_update":
		return "/m_update", args
	case strings.HasPrefix(cmd, "/m_") && len(cmd) > len("/m_"):
		return "model alias", []string{cmd[len("/m_"):]}
	case strings.HasPrefix(cmd, "/t_") && len(cmd) > len("/t_"):
		return "think level", []string{cmd[len("/t_"):]}
	case strings.HasPrefix(cmd, "/v_") && len(cmd) > len("/v_"):
		return "install version", []string{cmd[len("/v_"):]}
	case hasNumericSuffixCommand(cmd, "/s"):
		return "switch session", []string{cmd[len("/s"):]}
	case hasNumericSuffixCommand(cmd, "/d"):
		return "delete session", []string{cmd[len("/d"):]}
	default:
		return cmd, args
	}
}

func hasNumericSuffixCommand(cmd, prefix string) bool {
	if !strings.HasPrefix(cmd, prefix) || len(cmd) <= len(prefix) {
		return false
	}
	for _, c := range cmd[len(prefix):] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func sessionModeLabel(chatID string) string {
	if isGroupChatID(chatID) {
		return "групповая"
	}
	return "личная"
}

// sessionCard describes a session a command has just created or switched to.
func (d *daemon) sessionCard(title, chatID, sk string, sess *session.Session, footer string) string {
	orDefault := func(value string) string {
		if value == "" {
			return "по умолчанию"
		}
		return html.EscapeString(value)
	}
	return fmt.Sprintf(
		"%s: <code>%s</code>\n🧩 Тип: <code>%s</code>\n⚙️ Движок: <code>%s</code>\n🤖 Модель: <code>%s</code>\n🧠 Мышление: <code>%s</code>\n\n%s",
		title,
		html.EscapeString(sess.Name),
		sessionModeLabel(chatID),
		d.backendName(sk, sess),
		orDefault(sess.ModelRequested),
		orDefault(sess.Think),
		footer,
	)
}

// activeSession returns the chat's active session; a chat without one is told so.
func (d *daemon) activeSession(chatID, msgID, sk string) *session.Session {
	sess := d.store.Active(sk)
	if sess == nil {
		d.sendMessage(chatID, msgID, "Нет активной сессии")
	}
	return sess
}

// configure applies a command's settings to the active session and makes what came out the chat's
// template, so the next session starts the same way. nil means nothing changed and the chat has been
// told why.
func (d *daemon) configure(chatID, msgID, sk string, p settingsPatch) *session.Session {
	sess := d.activeSession(chatID, msgID, sk)
	if sess == nil {
		return nil
	}
	sess, err := d.changeSettings(sk, sess.KlaxID, p)
	if err != nil {
		d.sendMessage(chatID, msgID, refusalText(err, p))
		return nil
	}
	backend := d.backendName(sk, sess)
	d.store.UpdateScopeDefaults(sk, func(def *session.ScopeDefaults) {
		if p.touchesRun() {
			def.RunSettings = sess.RunSettings
			def.Backend = backend
		}
		if p.CWD != nil {
			def.CWD = sess.CWD
		}
	})
	d.saveStore()
	return sess
}

// refusalText is the page's reason, or the command that helps where a chat has one.
func refusalText(err error, p settingsPatch) string {
	var refused *uiErr
	switch {
	case errors.Is(err, session.ErrSessionNotFound):
		return "Нет активной сессии"
	case !errors.As(err, &refused):
		log.Printf("save settings: %v", err)
		return "❌ Не удалось сохранить настройки."
	case refused.code == "session-busy":
		return sessionBusyText
	case refused.status == http.StatusBadRequest && p.Think != nil:
		return "Уровень мышления недоступен для выбранной модели. Открой /think для актуального списка."
	case refused.status == http.StatusBadRequest:
		return "❌ " + html.EscapeString(refused.msg)
	}
	return html.EscapeString(refused.msg)
}

// handleRunSetting changes what the active session runs with and shows all its settings.
func (d *daemon) handleRunSetting(chatID, msgID, sk string, p settingsPatch) {
	if sess := d.configure(chatID, msgID, sk, p); sess != nil {
		d.sendMessage(chatID, msgID, d.settingsText(chatID, sk, sess))
	}
}

func (d *daemon) handleModelsUpdate(chatID, msgID, sk string) {
	sess := d.activeSession(chatID, msgID, sk)
	if sess == nil {
		return
	}
	if d.models == nil {
		d.sendMessage(chatID, msgID, "Каталог моделей недоступен")
		return
	}
	backend := d.backendName(sk, sess)
	d.mu.Lock()
	if d.draining {
		d.mu.Unlock()
		d.sendMessage(chatID, msgID, "Перезапуск: обнови список после запуска.")
		return
	}
	d.drainWg.Add(1)
	d.mu.Unlock()
	go func() {
		defer d.drainWg.Done()
		if _, err := d.models.Refresh(context.Background(), backend); err != nil {
			d.sendMessage(chatID, msgID, "Не удалось обновить список моделей: "+html.EscapeString(err.Error()))
			return
		}
		text := "Модели " + backend + " обновлены."
		current := d.store.Active(sk)
		if current != nil && current.KlaxID == sess.KlaxID && d.backendName(sk, current) == backend {
			text += "\n\n🤖 Модель:\n" + d.modelText(sk, current) + "\n🧠 Мышление:\n" + d.thinkText(sk, current)
		}
		d.sendMessage(chatID, msgID, text)
	}()
}

// handleModel shows the models, or requests one: "default" is the backend's own choice, any other
// name is taken as it is.
func (d *daemon) handleModel(chatID, msgID, sk string, args []string) {
	if len(args) == 0 {
		if sess := d.activeSession(chatID, msgID, sk); sess != nil {
			d.sendMessage(chatID, msgID, d.modelText(sk, sess))
		}
		return
	}
	model := args[0]
	if model == "default" {
		model = ""
	}
	d.handleRunSetting(chatID, msgID, sk, settingsPatch{ModelRequested: &model, unlistedModel: true})
}

// handleModelAlias requests a model by its menu shortcut (/m_<alias>).
func (d *daemon) handleModelAlias(chatID, msgID, sk, alias string) {
	model := alias
	if alias != "default" {
		var ok bool
		if model, ok = resolveModelCommand(d.modelsForBackend(d.backendName(sk, d.store.Active(sk))), alias); !ok {
			d.sendMessage(chatID, msgID, "Модель не найдена или команда неоднозначна. Открой /model для актуального списка.")
			return
		}
	}
	d.handleModel(chatID, msgID, sk, []string{model})
}

func (d *daemon) handleBackend(chatID, msgID, sk string, args []string) {
	if len(args) == 0 {
		if sess := d.activeSession(chatID, msgID, sk); sess != nil {
			d.sendMessage(chatID, msgID, d.backendText(sk, sess))
		}
		return
	}
	name := strings.ToLower(args[0])
	d.handleRunSetting(chatID, msgID, sk, settingsPatch{Backend: &name})
}

func (d *daemon) handleCWD(chatID, msgID, sk string, args []string) {
	var sess *session.Session
	if len(args) == 0 {
		sess = d.activeSession(chatID, msgID, sk)
	} else {
		cwd := strings.Join(args, " ")
		sess = d.configure(chatID, msgID, sk, settingsPatch{CWD: &cwd})
	}
	if sess != nil {
		d.sendMessage(chatID, msgID, fmt.Sprintf("📂 <code>%s</code>", html.EscapeString(pathutil.TildePathsInText(sess.CWD))))
	}
}

func (d *daemon) handleName(chatID, msgID, sk string, args []string) {
	if len(args) == 0 {
		d.sendMessage(chatID, msgID, "Использование: /name <имя>")
		return
	}
	name := strings.Join(args, " ")
	if d.configure(chatID, msgID, sk, settingsPatch{Name: &name}) != nil {
		d.sendMessage(chatID, msgID, d.sessionsText(sk))
	}
}

func (d *daemon) handleMenu(chatID, msgID string) {
	if transportPrefix(chatID) != "tg" {
		d.sendMessage(chatID, msgID, "Команда /menu доступна только в Telegram.")
		return
	}
	bot, ok := d.transports["tg"].(*tg.Bot)
	if !ok {
		d.sendMessage(chatID, msgID, "Telegram транспорт недоступен.")
		return
	}
	_, rawID, _ := d.transportFor(chatID)
	if err := bot.SetMyCommandsForChat(rawID, tgMenuCommands); err != nil {
		d.sendMessage(chatID, msgID, fmt.Sprintf("Ошибка: %v", err))
		return
	}
	d.sendMessage(chatID, msgID, "✅ Меню установлено.")
}

func (d *daemon) handleVerboseSet(chatID, msgID, sk, mode string) {
	if !isGroupChatID(chatID) {
		d.sendMessage(chatID, msgID, "❌ Команда /verbose работает только в групповых чатах.")
		return
	}
	if !d.isGroupChat(chatID) {
		d.sendMessage(chatID, msgID, "❌ Сначала включи режим группы: /group_on")
		return
	}
	sess := d.store.Active(sk)
	if mode != "on" && mode != "off" {
		d.sendMessage(chatID, msgID, d.verboseText(chatID))
		return
	}
	d.setGroupVerbose(chatID, mode == "on")
	if sess == nil {
		d.sendMessage(chatID, msgID, d.verboseText(chatID))
		return
	}
	d.sendMessage(chatID, msgID, d.settingsText(chatID, sk, sess))
}

func (d *daemon) handleAttachmentsSet(chatID, msgID, sk, mode string) {
	if !isGroupChatID(chatID) {
		d.sendMessage(chatID, msgID, "❌ Команда /attachments работает только в групповых чатах.")
		return
	}
	if !d.isGroupChat(chatID) {
		d.sendMessage(chatID, msgID, "❌ Сначала включи режим группы: /group_on")
		return
	}
	if mode != "on" && mode != "off" && mode != "any" {
		d.sendMessage(chatID, msgID, d.attachmentsText(chatID))
		return
	}
	d.setGroupAttachmentMode(chatID, mode)
	sess := d.store.Active(sk)
	if sess == nil {
		d.sendMessage(chatID, msgID, d.attachmentsText(chatID))
		return
	}
	d.sendMessage(chatID, msgID, d.settingsText(chatID, sk, sess))
}

func (d *daemon) handleSessionSwitch(chatID, msgID, sk, n string) {
	idx, err := strconv.Atoi(n)
	if err != nil {
		d.sendMessage(chatID, msgID, fmt.Sprintf("Нет сессии #%s", n))
		return
	}
	sess := d.store.Switch(sk, idx-1)
	if sess == nil {
		d.sendMessage(chatID, msgID, fmt.Sprintf("Нет сессии #%d", idx))
		return
	}
	d.saveStore()
	d.sendMessage(chatID, msgID, d.sessionCard("📌 Сессия", chatID, sk, sess, d.sessionsText(sk)))
}

func (d *daemon) handleSessionDelete(chatID, msgID, sk, n string) {
	idx, err := strconv.Atoi(n)
	if err != nil {
		d.sendMessage(chatID, msgID, fmt.Sprintf("Нет сессии #%s", n))
		return
	}
	pos := idx - 1
	sessions := d.store.SessionsFor(sk)
	if pos < 0 || pos >= len(sessions) {
		d.sendMessage(chatID, msgID, fmt.Sprintf("Нет сессии #%d", idx))
		return
	}
	target := sessions[pos]
	if target.Active {
		d.sendMessage(chatID, msgID, "Нельзя удалить активную сессию.")
		return
	}
	if d.isSessionBusy(sk, target.KlaxID) {
		d.sendMessage(chatID, msgID, "⏳ Сессия занята: дождись завершения или сначала переключись и /abort.")
		return
	}
	if _, err := d.closeSession(sk, target.KlaxID); err != nil {
		log.Printf("delete session: %v", err)
		d.sendMessage(chatID, msgID, "❌ Не удалось сохранить удаление сессии.")
		return
	}
	d.sendMessage(chatID, msgID, d.cleanupText(sk))
}

// addSession creates a session for a command and makes it active. nil means it was not saved and the
// chat has been told.
func (d *daemon) addSession(chatID, msgID, sk, name string) *session.Session {
	sess, err := d.createSession(sk, chatID, settingsPatch{Name: &name})
	if err != nil {
		log.Printf("save new session: %v", err)
		d.sendMessage(chatID, msgID, "❌ Не удалось сохранить новую сессию.")
	}
	return sess
}

// handleNew creates a session; /nuke then deletes every other one of the chat.
func (d *daemon) handleNew(chatID, msgID, sk string, args []string, nuke bool) {
	name := "session"
	if len(args) > 0 {
		name = strings.Join(args, " ")
	}
	sess := d.addSession(chatID, msgID, sk, name)
	if sess == nil {
		return
	}
	text := d.sessionCard("✅ Новая сессия", chatID, sk, sess, "Настроить: /settings")
	if nuke {
		deleted, aborted, err := d.deleteInactiveSessions(sk)
		text += fmt.Sprintf("\n\n💥 Снесено сессий: %d", deleted)
		if aborted > 0 {
			text += fmt.Sprintf("\n❌ Прервано занятых: %d", aborted)
		}
		if err != nil {
			log.Printf("delete inactive sessions: %v", err)
			text += "\n❌ Не удалось сохранить удаление остальных сессий."
		}
	}
	d.sendMessage(chatID, msgID, text)
}

// defaultSessionCWD resolves the working directory a fresh session would inherit
// (explicit /cwd default → chat cwd → user default → config default → home).
func (d *daemon) defaultSessionCWD(chatID, sk string) string {
	if cwd := d.scopeDefaults(sk).CWD; cwd != "" {
		return cwd
	}
	cwd := d.sessionCWD(chatID)
	if cwd == "" {
		cwd = d.userDefaultCWD(sk)
	}
	if cwd == "" {
		cwd = d.cfg.DefaultCWD
	}
	if cwd == "" {
		cwd, _ = os.UserHomeDir()
	}
	return cwd
}

// deleteInactiveSessions persists removal of each inactive session before aborting
// its queued and running work and deleting its files.
func (d *daemon) deleteInactiveSessions(sk string) (deleted, aborted int, err error) {
	sessions := d.store.SessionsFor(sk)
	for i := len(sessions) - 1; i >= 0; i-- {
		s := sessions[i]
		if s.Active {
			continue
		}
		wasAborted, err := d.closeSession(sk, s.KlaxID)
		if err != nil {
			return deleted, aborted, err
		}
		if wasAborted {
			aborted++
		}
		deleted++
	}
	return deleted, aborted, nil
}

// parseCommand splits a command into its name — lowercase, without the @botname suffix (e.g.
// /sessions@klax_bot → /sessions) — and arguments; menu shortcuts become the command they stand for.
func parseCommand(text string) (string, []string) {
	parts := strings.Fields(text)
	cmd, _, _ := strings.Cut(parts[0], "@")
	lower := strings.ToLower(cmd)
	if strings.HasPrefix(lower, "/m_") && lower != "/m_default" && lower != "/m_update" {
		cmd = "/m_" + cmd[len("/m_"):] // a model alias keeps its case
	} else {
		cmd = lower
	}
	return normalizeCommand(cmd, parts[1:])
}

func (d *daemon) handleCommand(chatID, msgID, text string) {
	cmd, args := parseCommand(text)
	sk := d.sessionKey(chatID)
	reply := func(text string) { d.sendMessage(chatID, msgID, text) }
	option := "" // the word of commands that take one
	if len(args) > 0 {
		option = strings.ToLower(args[0])
	}

	switch cmd {
	case "/start", "/help", "/h":
		reply(helpText())
	case "/status", "/?":
		reply(d.statusText(sk))
	case "/sessions", "/session", "/s":
		reply(d.sessionsText(sk))
	case "/cleanup":
		reply(d.cleanupText(sk))
	case "/menu":
		d.handleMenu(chatID, msgID)
	case "/new", "/nuke":
		d.handleNew(chatID, msgID, sk, args, cmd == "/nuke")
	case "/name":
		d.handleName(chatID, msgID, sk, args)
	case "/cwd":
		d.handleCWD(chatID, msgID, sk, args)
	case "/model", "/models", "/m":
		d.handleModel(chatID, msgID, sk, args)
	case "/think", "/thinking", "/t":
		if sess := d.activeSession(chatID, msgID, sk); sess != nil {
			reply(d.thinkText(sk, sess))
		}
	case "/verbose":
		d.handleVerboseSet(chatID, msgID, sk, option)
	case "/attachments":
		d.handleAttachmentsSet(chatID, msgID, sk, option)
	case "/settings", "/setting":
		if sess := d.activeSession(chatID, msgID, sk); sess != nil {
			reply(d.settingsText(chatID, sk, sess))
		}
	case "/groups", "/group", "/g":
		d.handleGroups(chatID, msgID, args)
	case "/transports":
		d.handleTransports(chatID, msgID, args)
	case "/rich":
		d.handleRich(chatID, msgID, option)
	case "/backend":
		d.handleBackend(chatID, msgID, sk, args)
	case "/update":
		go func() {
			text, err := updateText()
			if err != nil {
				text = fmt.Sprintf("❌ %v", err)
			}
			reply(text)
		}()
	case "/usage":
		d.handleUsage(chatID, msgID, sk)
	case "/abort":
		// The session the user is interacting with. Background runs in other sessions of the
		// same chat keep going; switch to them and /abort there if needed.
		active := d.activeSession(chatID, msgID, sk)
		switch {
		case active == nil:
		case d.abortSession(sk, active.KlaxID, false):
			reply(abortReplyText)
		default:
			reply(noActiveSessionMessagesText)
		}
	case "/m_update":
		d.handleModelsUpdate(chatID, msgID, sk)
	case "model alias":
		d.handleModelAlias(chatID, msgID, sk, args[0])
	case "think level":
		think := args[0]
		if think == "default" {
			think = ""
		}
		d.handleRunSetting(chatID, msgID, sk, settingsPatch{Think: &think})
	case "switch session":
		d.handleSessionSwitch(chatID, msgID, sk, args[0])
	case "delete session":
		d.handleSessionDelete(chatID, msgID, sk, args[0])
	case "install version":
		go d.installVersion(chatID, msgID, tagFromAlias(args[0]))
	default:
		reply(fmt.Sprintf("Неизвестная команда: %s\nНапиши /help", cmd))
	}
}

func (d *daemon) handleGroups(chatID, msgID string, args []string) {
	// /groups — list all enabled group chats
	if len(args) == 0 {
		d.sendMessage(chatID, msgID, d.groupsText())
		return
	}
	sk := d.sessionKey(chatID)
	switch strings.ToLower(args[0]) {
	case "on":
		if !isGroupChatID(chatID) {
			d.sendMessage(chatID, msgID, "❌ Команда /groups on работает только в групповых чатах.")
			return
		}
		cwd := d.defaultSessionCWD(chatID, sk)
		if cwd == "" {
			d.sendMessage(chatID, msgID, "❌ Не удалось определить директорию группы.")
			return
		}
		d.enableGroupChat(chatID, cwd)
		// Create a fresh session for group mode with the correct CWD, unless the
		// CURRENTLY ACTIVE session already has it — checking any historical (now
		// inactive) session here would leave an unrelated active session in place
		// while the group registry points elsewhere.
		sess := d.store.Active(sk)
		if sess == nil || sess.CWD != cwd {
			sess = d.addSession(chatID, msgID, sk, "group")
		}
		if sess != nil {
			d.sendMessage(chatID, msgID, d.settingsText(chatID, sk, sess))
		}
	case "off":
		target := chatID
		if len(args) > 1 {
			target = args[1]
		}
		d.disableGroupChat(target)
		if target == chatID && isGroupChatID(chatID) {
			if sess := d.activeSession(chatID, msgID, sk); sess != nil {
				d.sendMessage(chatID, msgID, d.settingsText(chatID, sk, sess))
			}
			return
		}
		d.sendMessage(chatID, msgID, fmt.Sprintf("❌ Режим группы выключен: <code>%s</code>", html.EscapeString(target)))
	default:
		d.sendMessage(chatID, msgID, "Использование: /groups [on | off [id]]")
	}
}

func (d *daemon) groupsText() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.groupChats) == 0 {
		return "Нет активных групп."
	}
	keys := make([]string, 0, len(d.groupChats))
	for id := range d.groupChats {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	var sb strings.Builder
	sb.WriteString("Группы:\n")
	for _, id := range keys {
		verbose := "on"
		if enabled, ok := d.groupVerb[id]; ok && !enabled {
			verbose = "off"
		}
		sb.WriteString(fmt.Sprintf("- <code>%s</code>\n  📂 <code>%s</code>\n  🗣 verbose: <code>%s</code>\n", html.EscapeString(id), html.EscapeString(pathutil.TildePathsInText(d.groupChats[id])), verbose))
	}
	return sb.String()
}

const transportsUsage = "Использование: /transports [on|off <tg|max|vk|ym>]"

// handleTransports lists the messengers or turns one on or off: /transports [on|off <name>].
func (d *daemon) handleTransports(chatID, msgID string, args []string) {
	if len(args) == 0 {
		d.sendPlain(chatID, msgID, d.transportsText())
		return
	}
	if len(args) != 2 {
		d.sendMessage(chatID, msgID, transportsUsage)
		return
	}
	name := strings.ToLower(args[1])
	switch name {
	case "max":
		name = "mx"
	case "telegram":
		name = "tg"
	case "yandex":
		name = "ym"
	}
	// The web UI is a transport for reply delivery but not a pollable
	// messenger — it is not toggleable here.
	if name == uiPrefix {
		d.sendMessage(chatID, msgID, "Транспорт ui не управляется через /transports.")
		return
	}
	if _, ok := d.transports[name]; !ok {
		d.sendMessage(chatID, msgID, fmt.Sprintf("Транспорт %q не настроен.", name))
		return
	}
	switch strings.ToLower(args[0]) {
	case "on":
		d.mu.Lock()
		delete(d.disabled, name)
		d.mu.Unlock()
		d.connect(name) // revalidate: the transport may never have passed its handshake
	case "off":
		if name == transportPrefix(chatID) {
			d.sendMessage(chatID, msgID, "Нельзя отключить транспорт, через который идёт команда.")
			return
		}
		d.stopPoll(name)
		d.mu.Lock()
		d.disabled[name] = true
		d.mu.Unlock()
	default:
		d.sendMessage(chatID, msgID, transportsUsage)
		return
	}
	d.saveDisabled()
	d.sendPlain(chatID, msgID, d.transportsText())
}

func (d *daemon) transportsText() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var sb strings.Builder
	sb.WriteString("Транспорты:\n")
	for _, name := range transportOrder {
		if _, ok := d.transports[name]; !ok {
			continue
		}
		if d.disabled[name] {
			sb.WriteString(fmt.Sprintf("  %s — выкл\n", name))
		} else {
			sb.WriteString(fmt.Sprintf("  %s — вкл\n", name))
		}
	}
	return sb.String()
}

// installVersion installs a release and ends its progress message with the outcome.
func (d *daemon) installVersion(chatID, msgID, tag string) {
	t, _, format := d.transportFor(chatID)
	if t == nil {
		return
	}
	progress := fmt.Sprintf("⏳ Устанавливаю %s...", tag)
	chain, err := d.syncFinalMessageChainChunks(chatID, msgID, nil, []string{progress}, format)
	if err != nil {
		return
	}
	bin, _ := os.Executable()
	outcome := "✅ Релизная версия установлена, перезапускаюсь..."
	if out, err := exec.Command(bin, "fallback", tag).CombinedOutput(); err != nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		outcome = "❌ " + lines[len(lines)-1]
	}
	_, _ = d.syncFinalMessageChainChunks(chatID, msgID, chain, []string{progress + "\n" + outcome}, "")
}

// saveDisabled persists the disabled transports set to config.
func (d *daemon) saveDisabled() {
	d.mu.Lock()
	defer d.mu.Unlock()
	list := make([]string, 0, len(d.disabled))
	for name := range d.disabled {
		list = append(list, name)
	}
	sort.Strings(list)
	d.cfg.DisabledTransports = list
	if err := config.Save(d.cfg); err != nil {
		log.Printf("save config: %v", err)
	}
}

// handleRich toggles Rich Message formatting for Telegram. It is a global setting
// (not per-session, not per-chat): all Telegram replies switch between Rich HTML
// (sendRichMessage) and legacy parse_mode=HTML. MAX/VK are unaffected.
func (d *daemon) handleRich(chatID, msgID, option string) {
	switch option {
	case "on", "off":
		d.setRich(option == "on")
	case "":
	default:
		d.sendMessage(chatID, msgID, "Использование: /rich [on|off]")
		return
	}
	d.sendPlain(chatID, msgID, d.richStatusText())
}

func (d *daemon) setRich(v bool) {
	// Persist first, then commit the live atomic only on success, so a failed save
	// can't leave the in-memory and on-disk values disagreeing.
	d.mu.Lock()
	defer d.mu.Unlock()
	prev := d.cfg.TelegramRich
	d.cfg.TelegramRich = v
	if err := config.Save(d.cfg); err != nil {
		d.cfg.TelegramRich = prev
		log.Printf("save config: %v", err)
		return
	}
	d.tgRich.Store(v)
}

func (d *daemon) richStatusText() string {
	if d.tgRich.Load() {
		return "Rich-форматирование Telegram: вкл\n/rich off — вернуть legacy HTML"
	}
	return "Rich-форматирование Telegram: выкл (legacy HTML)\n/rich on — включить"
}
