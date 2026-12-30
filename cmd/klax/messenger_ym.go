package main

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"strconv"

	"github.com/PiDmitrius/klax/internal/inbound"
	"github.com/PiDmitrius/klax/internal/session"
	"github.com/PiDmitrius/klax/internal/timing"
	"github.com/PiDmitrius/klax/internal/turnaudit"
	"github.com/PiDmitrius/klax/internal/ym"
)

func (d *daemon) openYM(token string) channel {
	bot := ym.New(token)
	return channel{
		Transport: bot,
		hello: func() error {
			me, err := bot.GetMe()
			if err != nil {
				return err
			}
			if err := bot.DrainUpdates(); err != nil {
				log.Printf("warning: ym drain updates: %v", err)
			}
			registerSelfMentionTrigger(me.Login)
			log.Printf("[OK] Yandex Messenger bot: [%s] %s", me.ID, me.Login)
			return nil
		},
		run: func(ctx context.Context) {
			receive(ctx, d, "ym", timing.ShortPollPause, bot.GetUpdates, func(u ym.Update) (posting, bool) { return d.readYM(bot, u) })
		},
	}
}

func (d *daemon) readYM(bot *ym.Bot, u ym.Update) (posting, bool) {
	// chat.type is the authoritative signal, NOT whether chat.id is
	// empty: contrary to the documented shape, a private update's
	// chat.id is NOT empty in practice — it's a composite per-dialog
	// id ("<bot_id>_<user_id>"), neither a login nor a routable
	// chat_id. Addressing a private chat must use the sender's login
	// (see ym.IsLogin/IsGroup, and YM_API_NOTES.md).
	private := u.Chat.Type == "private"
	addr := u.Chat.ID
	if private {
		addr = u.From.Login
	}
	if addr == "" {
		return posting{}, false
	}
	p := posting{
		chatID: "ym:" + addr,
		sender: "ym:" + u.From.Login,
		ids:    fmt.Sprintf("login: %s\nid: %s", u.From.Login, u.From.ID),
		text:   u.Text,
		origin: inbound.Origin{
			Transport: "ym",
			Chat:      inbound.Chat{ID: addr, Type: u.Chat.Type, ThreadID: turnaudit.UnixID(u.Chat.ThreadID)},
			Message:   inbound.Message{ID: strconv.FormatInt(u.MessageID, 10), SentAt: turnaudit.UnixSeconds(u.Timestamp)},
			Sender:    inbound.Sender{ID: u.From.ID, Username: u.From.Login, DisplayName: u.From.DisplayName},
		},
	}
	// A thread is its own independent group (own CWD, own session
	// list, own /groups on|off) — it just inherits the parent
	// group's on|off state once, the first time the thread is seen.
	if u.Chat.ThreadID != 0 && !private {
		p.chatID = d.ymThreadChatID(p.chatID, u.Chat.ThreadID)
	}
	if !private {
		p.ids += fmt.Sprintf("\nchat_id: %s", u.Chat.ID)
	}
	if u.Chat.ThreadID != 0 {
		p.ids += fmt.Sprintf("\nthread_id: %d", u.Chat.ThreadID)
	}
	// Images come in groups of size variants. Yandex Messenger has no separate voice/audio type
	// (see YM_API_NOTES.md) — any non-image attachment arrives as File.
	file := func(kind, label, fileID, name string) {
		p.files = append(p.files, postedFile{kind, label, func() ([]byte, string, error) {
			data, err := bot.DownloadFile(fileID)
			return data, name, err
		}})
	}
	for _, group := range u.Images {
		if img := ym.BestImage(group); img != nil {
			file("image", "изображение", img.FileID, cmp.Or(img.Name, "image.jpg"))
		}
	}
	if u.File != nil {
		file("file", fileLabel("файл", u.File.Name), u.File.ID, cmp.Or(u.File.Name, "file"))
	}
	return p, true
}

// ymThreadChatID returns the per-thread chatID for a ym group/channel
// message: parentChatID ("ym:<chat_id>") with the thread id encoded onto it
// via ym.EncodeThreadChatID (escaped, not just concatenated — see there for
// why). A thread continues its parent group rather than starting a fresh
// space — its own session list and own /groups on|off from the moment it's
// first seen, but seeded from the parent: the SAME working directory (not a
// new groups/<...> sibling) and the parent's current scope defaults (backend,
// model, thinking — the exact set Store.New/Ensure already uses
// to seed any brand-new session, just sourced from the parent chat here
// instead of the built-in fallback). This happens once, right here, the
// first time this thread's chatID is encountered; after that the two evolve
// completely independently, same as any other two distinct group chats.
// sendMsg/EditMessage parse the encoded suffix back out (see ym.splitThread)
// so replies stay inside the thread instead of leaking to the parent's main
// channel.
//
// "First time" means neither a session nor a GroupMode marker exists. The
// marker survives session removal, while the session check preserves the
// already-independent state of threads created before the marker existed.
func (d *daemon) ymThreadChatID(parentChatID string, threadID int64) string {
	chatID := ym.EncodeThreadChatID(parentChatID, threadID)
	sk := d.sessionKey(chatID)
	threadDefaults := d.store.ScopeDefaults(sk)
	firstSeen := (threadDefaults == nil || threadDefaults.GroupMode == nil) && d.store.Active(sk) == nil
	if parent, on := d.group(parentChatID); firstSeen && on {
		// The parent's ScopeDefaults.CWD is the live truth (kept in sync by
		// /cwd, same as Backend/Model/Think), not the groupChats
		// registry: that registry is only seeded once at /groups on time and
		// never updated afterwards, so after a /cwd override it still holds
		// the group's original auto-assigned directory. Using it here would
		// silently resurrect that stale default instead of continuing the
		// group's actual, current workspace.
		parentDefaults := d.store.EnsureScopeDefaults(parentChatID, d.fallbackScopeDefaults())
		cwd := parentDefaults.CWD
		if cwd == "" {
			cwd = parent.cwd
		}
		if cwd == "" {
			cwd = d.sessionCWD(chatID) // defensive fallback; isGroupChat(parentChatID) implies one of the above is normally set
		}
		attachmentMode := d.groupAttachmentMode(parentChatID)
		d.store.UpdateScopeDefaults(sk, func(def *session.ScopeDefaults) {
			*def = *parentDefaults
			def.CWD = cwd
			def.GroupMode = &on
			def.GroupVerbose = &parent.verbose
			def.GroupAttachmentMode = attachmentMode
		})
		d.saveStore()
	}
	return chatID
}
