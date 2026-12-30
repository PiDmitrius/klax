package main

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/PiDmitrius/klax/internal/inbound"
	"github.com/PiDmitrius/klax/internal/tg"
	"github.com/PiDmitrius/klax/internal/turnaudit"
)

var tgMenuCommands = []tg.BotCommand{
	{Command: "status", Description: "Статус"},
	{Command: "sessions", Description: "Сессии"},
	{Command: "new", Description: "Новая сессия"},
	{Command: "settings", Description: "Настройки"},
	{Command: "abort", Description: "Прервать"},
}

func (d *daemon) openTG(token string) channel {
	bot := tg.New(token)
	return channel{
		Transport: bot,
		format:    "html",
		hello: func() error {
			me, err := bot.GetMe()
			if err != nil {
				return err
			}
			if err := bot.DrainUpdates(); err != nil {
				log.Printf("warning: tg drain updates: %v", err)
			}
			bot.SetMyCommands(tgMenuCommands)
			registerSelfMentionTrigger(me.Username)
			log.Printf("[OK] Telegram bot: @%s", me.Username)
			return nil
		},
		run: func(ctx context.Context) {
			receive(ctx, d, "tg", 0, bot.GetUpdates, func(u tg.Update) (posting, bool) { return readTG(bot, u) })
		},
	}
}

func readTG(bot *tg.Bot, u tg.Update) (posting, bool) {
	msg := u.Message
	if msg == nil {
		return posting{}, false
	}
	text, media := msg.InboundContent()
	p := posting{
		chatID: fmt.Sprintf("tg:%d", msg.Chat.ID),
		sender: fmt.Sprintf("tg:%d", msg.From.ID),
		ids:    fmt.Sprintf("user_id: %d\nchat_id: %d", msg.From.ID, msg.Chat.ID),
		text:   text,
		origin: inbound.Origin{
			Transport: "tg",
			Chat:      inbound.Chat{ID: strconv.FormatInt(msg.Chat.ID, 10), Type: msg.Chat.Type, Title: msg.Chat.Title},
			Message:   inbound.Message{ID: strconv.Itoa(msg.MessageID), SentAt: turnaudit.UnixSeconds(int64(msg.Date))},
			Sender:    inbound.Sender{ID: strconv.FormatInt(msg.From.ID, 10), Username: msg.From.Username, DisplayName: strings.TrimSpace(msg.From.FirstName + " " + msg.From.LastName)},
		},
	}
	file := func(kind, label, fileID, name string) {
		p.files = append(p.files, postedFile{kind, label, func() ([]byte, string, error) {
			data, stored, err := bot.DownloadFile(fileID) // stored is the server's own name for it
			return data, cmp.Or(name, stored), err
		}})
	}
	if photo := msg.BestPhoto(); photo != nil {
		file("photo", "фото", photo.FileID, "")
	}
	if doc := msg.Document; doc != nil {
		file("document", fileLabel("файл", doc.FileName), doc.FileID, doc.FileName)
	}
	if msg.Voice != nil {
		file("voice", "voice", msg.Voice.FileID, "voice.oga")
	}
	if audio := msg.Audio; audio != nil {
		file("audio", fileLabel("audio", audio.FileName), audio.FileID, audio.FileName)
	}
	for _, m := range media {
		file("rich "+m.Kind, fileLabel("вложение", m.FileName), m.FileID, m.FileName)
	}
	return p, true
}

// handleMenu sets the chat's command menu.
func (d *daemon) handleMenu(chatID, msgID string) {
	if transportPrefix(chatID) != "tg" {
		d.sendMessage(chatID, msgID, "Команда /menu доступна только в Telegram.")
		return
	}
	t, rawID, _ := d.transportFor(chatID)
	bot, ok := t.(*tg.Bot)
	if !ok {
		d.sendMessage(chatID, msgID, "Telegram транспорт недоступен.")
		return
	}
	if err := bot.SetMyCommandsForChat(rawID, tgMenuCommands); err != nil {
		d.sendMessage(chatID, msgID, fmt.Sprintf("Ошибка: %v", err))
		return
	}
	d.sendMessage(chatID, msgID, "✅ Меню установлено.")
}
