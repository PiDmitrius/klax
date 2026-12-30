package main

import (
	"context"
	"fmt"
	"log"
	"strconv"

	"github.com/PiDmitrius/klax/internal/inbound"
	"github.com/PiDmitrius/klax/internal/vk"
)

func (d *daemon) openVK(token string) channel {
	bot := vk.New(token)
	return channel{
		Transport: bot,
		hello: func() error {
			group, err := bot.GetMe()
			if err != nil {
				return err
			}
			if err := bot.DrainUpdates(); err != nil {
				log.Printf("warning: vk drain updates: %v", err)
			}
			log.Printf("[OK] VK group: [%d] %s", group.ID, group.Name)
			return nil
		},
		run: func(ctx context.Context) { receive(ctx, d, "vk", 0, bot.GetUpdates, readVK) },
	}
}

// readVK takes only the text: attachments of a VK message are not fetched.
func readVK(u vk.Update) (posting, bool) {
	if u.Type != "message_new" {
		return posting{}, false
	}
	mn, err := vk.ParseMessageNew(u)
	if err != nil {
		log.Printf("vk: parse message_new: %v", err)
		return posting{}, false
	}
	msg := mn.Message
	return posting{
		chatID: fmt.Sprintf("vk:%d", msg.PeerID),
		sender: fmt.Sprintf("vk:%d", msg.FromID),
		ids:    fmt.Sprintf("from_id: %d\npeer_id: %d", msg.FromID, msg.PeerID),
		text:   msg.Text,
		origin: inbound.Origin{
			Transport: "vk",
			Chat:      inbound.Chat{ID: strconv.Itoa(msg.PeerID)},
			Message:   inbound.Message{ID: strconv.Itoa(msg.ID)},
			Sender:    inbound.Sender{ID: strconv.Itoa(msg.FromID)},
		},
	}, true
}
