package main

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/PiDmitrius/klax/internal/inbound"
	"github.com/PiDmitrius/klax/internal/max"
	"github.com/PiDmitrius/klax/internal/turnaudit"
)

func (d *daemon) openMAX(token string) channel {
	bot := max.New(token)
	return channel{
		Transport: bot,
		format:    "html",
		hello: func() error {
			me, err := bot.GetMe()
			if err != nil {
				return err
			}
			if err := bot.DrainUpdates(); err != nil {
				log.Printf("warning: max drain updates: %v", err)
			}
			log.Printf("[OK] MAX bot: [%d] %s (@%s)", me.UserID, me.Name, me.Username)
			return nil
		},
		run: func(ctx context.Context) {
			receive(ctx, d, "mx", 0, bot.GetUpdates, func(u max.Update) (posting, bool) { return readMAX(bot, u) })
		},
	}
}

func readMAX(bot *max.Bot, u max.Update) (posting, bool) {
	if u.UpdateType != "message_created" {
		return posting{}, false
	}
	from, to, body := u.Message.Sender, u.Message.Recipient, u.Message.Body
	p := posting{
		sender: fmt.Sprintf("mx:%d", from.UserID),
		ids:    fmt.Sprintf("user_id: %d", from.UserID),
		text:   body.Text,
	}
	if to.ChatType == "dialog" {
		p.chatID = p.sender
	} else {
		p.chatID = fmt.Sprintf("mx:%d", to.ChatID)
	}
	if to.ChatID != 0 {
		p.ids += fmt.Sprintf("\nchat_id: %d", to.ChatID)
	}
	p.origin = inbound.Origin{
		Transport: "mx",
		Chat:      inbound.Chat{ID: strings.TrimPrefix(p.chatID, "mx:"), Type: to.ChatType},
		Message:   inbound.Message{ID: body.Mid, SentAt: turnaudit.UnixMillis(u.Message.Timestamp)},
		Sender:    inbound.Sender{ID: strconv.FormatInt(from.UserID, 10), Username: from.Username, DisplayName: from.Name},
	}
	for _, att := range body.ParseAttachments() {
		p.files = append(p.files, postedFile{att.Type, fileLabel(att.Type, att.Filename), func() ([]byte, string, error) {
			data, err := bot.DownloadURL(att.URL)
			return data, att.Filename, err
		}})
	}
	return p, true
}
