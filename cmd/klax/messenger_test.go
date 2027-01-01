package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/PiDmitrius/klax/internal/config"
	"github.com/PiDmitrius/klax/internal/inbound"
	"github.com/PiDmitrius/klax/internal/max"
	"github.com/PiDmitrius/klax/internal/session"
	"github.com/PiDmitrius/klax/internal/tg"
	"github.com/PiDmitrius/klax/internal/timing"
	"github.com/PiDmitrius/klax/internal/vk"
	"github.com/PiDmitrius/klax/internal/ym"
)

func decodeUpdate[U any](t *testing.T, text string) (u U) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), &u); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestReadUpdates(t *testing.T) {
	d := newTestDaemon(t)
	telegram := func(text string) (posting, bool) { return readTG(tg.New("t"), decodeUpdate[tg.Update](t, text)) }
	maxBot := func(text string) (posting, bool) { return readMAX(max.New("t"), decodeUpdate[max.Update](t, text)) }
	vkontakte := func(text string) (posting, bool) { return readVK(decodeUpdate[vk.Update](t, text)) }
	yandex := func(text string) (posting, bool) { return d.readYM(ym.New("t"), decodeUpdate[ym.Update](t, text)) }
	for _, tc := range []struct {
		name, update      string
		read              func(string) (posting, bool)
		chat, sender, ids string
		files             []string
		origin            inbound.Origin
	}{
		{"telegram group", `{"message":{"message_id":7,"date":1,"from":{"id":2,"username":"u","first_name":"A","last_name":"B"},"chat":{"id":-5,"type":"group","title":"T"},"text":"hi",
			"photo":[{"file_id":"p"}],"document":{"file_id":"d","file_name":"a.txt"},"voice":{"file_id":"v"},"audio":{"file_id":"s"}}}`, telegram,
			"tg:-5", "tg:2", "user_id: 2\nchat_id: -5", []string{"фото", `файл "a.txt"`, "voice", "audio"},
			inbound.Origin{Transport: "tg", Chat: inbound.Chat{ID: "-5", Type: "group", Title: "T"}, Message: inbound.Message{ID: "7", SentAt: "1970-01-01T00:00:01Z"}, Sender: inbound.Sender{ID: "2", Username: "u", DisplayName: "A B"}}},
		{"max dialog", `{"update_type":"message_created","message":{"sender":{"user_id":2,"name":"A","username":"u"},"recipient":{"chat_id":5,"chat_type":"dialog"},"timestamp":1000,
			"body":{"mid":"m7","text":"hi","attachments":[{"type":"file","filename":"a.txt","payload":{"url":"https://files.test/a"}}]}}}`, maxBot,
			"mx:2", "mx:2", "user_id: 2\nchat_id: 5", []string{`file "a.txt"`},
			inbound.Origin{Transport: "mx", Chat: inbound.Chat{ID: "2", Type: "dialog"}, Message: inbound.Message{ID: "m7", SentAt: "1970-01-01T00:00:01Z"}, Sender: inbound.Sender{ID: "2", Username: "u", DisplayName: "A"}}},
		{"max chat", `{"update_type":"message_created","message":{"sender":{"user_id":2},"recipient":{"chat_id":-5,"chat_type":"chat"},"timestamp":1000,"body":{"mid":"m8","text":"hi"}}}`, maxBot,
			"mx:-5", "mx:2", "user_id: 2\nchat_id: -5", nil,
			inbound.Origin{Transport: "mx", Chat: inbound.Chat{ID: "-5", Type: "chat"}, Message: inbound.Message{ID: "m8", SentAt: "1970-01-01T00:00:01Z"}, Sender: inbound.Sender{ID: "2"}}},
		{"vk", `{"type":"message_new","object":{"message":{"id":7,"from_id":2,"peer_id":2000000005,"text":"hi"}}}`, vkontakte,
			"vk:2000000005", "vk:2", "from_id: 2\npeer_id: 2000000005", nil,
			inbound.Origin{Transport: "vk", Chat: inbound.Chat{ID: "2000000005"}, Message: inbound.Message{ID: "7"}, Sender: inbound.Sender{ID: "2"}}},
		{"yandex private", `{"message_id":7,"timestamp":1,"chat":{"type":"private","id":"8_9"},"from":{"id":"u2","login":"a@example.org","display_name":"A"},"text":"hi","images":[[{"file_id":"i"}]],"file":{"id":"f","name":"a.txt"}}`, yandex,
			"ym:a@example.org", "ym:a@example.org", "login: a@example.org\nid: u2", []string{"изображение", `файл "a.txt"`},
			inbound.Origin{Transport: "ym", Chat: inbound.Chat{ID: "a@example.org", Type: "private"}, Message: inbound.Message{ID: "7", SentAt: "1970-01-01T00:00:01Z"}, Sender: inbound.Sender{ID: "u2", Username: "a@example.org", DisplayName: "A"}}},
		{"yandex thread", `{"message_id":7,"timestamp":1,"chat":{"type":"group","id":"0/0/g","thread_id":77},"from":{"id":"u2","login":"a@example.org"},"text":"hi"}`, yandex,
			ym.EncodeThreadChatID("ym:0/0/g", 77), "ym:a@example.org", "login: a@example.org\nid: u2\nchat_id: 0/0/g\nthread_id: 77", nil,
			inbound.Origin{Transport: "ym", Chat: inbound.Chat{ID: "0/0/g", Type: "group", ThreadID: "77"}, Message: inbound.Message{ID: "7", SentAt: "1970-01-01T00:00:01Z"}, Sender: inbound.Sender{ID: "u2", Username: "a@example.org"}}},
	} {
		p, ok := tc.read(tc.update)
		var files []string
		for _, f := range p.files {
			files = append(files, f.label)
		}
		if !ok || p.chatID != tc.chat || p.sender != tc.sender || p.ids != tc.ids || p.text != "hi" || !slices.Equal(files, tc.files) || p.origin != tc.origin {
			t.Errorf("%s: %+v (files %q, taken %v)\nwant chat %q, sender %q, ids %q, files %q, origin %+v", tc.name, p, files, ok, tc.chat, tc.sender, tc.ids, tc.files, tc.origin)
		}
	}
	for name, refused := range map[string]func() (posting, bool){
		"telegram service update": func() (posting, bool) { return telegram(`{"update_id":1}`) },
		"max service update":      func() (posting, bool) { return maxBot(`{"update_type":"bot_started"}`) },
		"vk service update":       func() (posting, bool) { return vkontakte(`{"type":"message_reply","object":{}}`) },
		"vk broken message":       func() (posting, bool) { return vkontakte(`{"type":"message_new","object":"x"}`) },
		"yandex without address":  func() (posting, bool) { return yandex(`{"chat":{"type":"private"},"text":"x"}`) },
	} {
		if p, ok := refused(); ok {
			t.Errorf("%s was read as a message: %+v", name, p)
		}
	}
}

// Anyone gets the answer to /id and nothing else; whoever is allowed is known by the direct chat,
// a login in any case.
func TestPostingIsTakenFromAllowedSenders(t *testing.T) {
	tp := &fakeTransport{}
	d := newTestDeliveryDaemon(tp)
	d.channels["ym"] = channel{Transport: tp}
	d.cfg = &config.Config{AllowedUsers: []int64{1}, YmAllowedUsers: []string{"", "Al@example.org"}}
	d.draining = true // what is accepted is only stored
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	var err error
	if d.store, err = session.LoadStore(); err != nil {
		t.Fatal(err)
	}
	d.runners = make(map[runnerKey]*sessionRunner)
	stored := func(chatID string) int {
		sess := d.store.Active(chatID)
		if sess == nil {
			return 0
		}
		turns, err := d.sessionStore(chatID, sess.KlaxID).InboundLog()
		if err != nil {
			t.Fatal(err)
		}
		return len(turns)
	}
	for _, tc := range []struct {
		chatID, text string
		taken        int
		sent         string
	}{
		{"tg:9", "/id", 0, "who"},
		{"tg:9", " /id@klax_bot now", 0, "who"},
		{"tg:9", "hi", 0, ""},
		{"ym:", "hi", 0, ""},
		{"tg:1", "", 0, ""},
		{"tg:1", "hi", 1, ""},
		{"ym:al@Example.org", "hi", 1, ""},
	} {
		tp.sendLog = nil
		d.handlePosting(posting{chatID: tc.chatID, sender: tc.chatID, ids: "who", text: tc.text})
		sent := ""
		for _, call := range tp.sendLog {
			sent += call.text
		}
		if stored(tc.chatID) != tc.taken || sent != tc.sent {
			t.Fatalf("%s %q: %d stored, sent %q; want %d, %q", tc.chatID, tc.text, stored(tc.chatID), sent, tc.taken, tc.sent)
		}
	}
	tp.sendLog = nil
	d.handlePosting(posting{chatID: "tg:1", sender: "tg:1", files: []postedFile{
		{"document", `файл "a.txt"`, func() ([]byte, string, error) { return nil, "", errors.New("gone") }},
		{"document", `файл "b.txt"`, func() ([]byte, string, error) { return []byte("B"), "b.txt", nil }},
	}})
	sess := d.store.Active("tg:1")
	turns, err := d.sessionStore("tg:1", sess.KlaxID).InboundLog()
	if err != nil || len(turns) != 2 || len(turns[1].Files) != 1 || !strings.HasSuffix(turns[1].Files[0], "-b.txt") {
		t.Fatalf("turns = %+v, %v; want the file that could be fetched", turns, err)
	}
	if len(tp.sendLog) != 1 || !strings.Contains(tp.sendLog[0].text, `файл "a.txt": gone`) {
		t.Fatalf("the lost file is not reported: %+v", tp.sendLog)
	}
	d.groupChats = map[string]groupMode{"tg:-1": {}}
	for _, chatID := range []string{"tg:9", "tg:-1"} { // from a stranger and past the bot in a group
		d.handlePosting(posting{chatID: chatID, sender: "tg:9", text: "hi", files: []postedFile{
			{"document", "файл", func() ([]byte, string, error) {
				t.Errorf("%s: a file nobody takes is fetched", chatID)
				return nil, "", nil
			}},
		}})
	}
}

// The document a Telegram user sends keeps its own name, not the one the server stores it under.
func TestTelegramFileNames(t *testing.T) {
	bot := tg.New("t")
	defer swapNetwork(func(path string) string {
		if strings.HasSuffix(path, "/getFile") {
			return `{"ok":true,"result":{"file_path":"documents/file_1.pdf"}}`
		}
		return "data"
	})()
	for update, want := range map[string]string{
		`{"message":{"document":{"file_id":"d","file_name":"report.pdf"}}}`: "report.pdf",
		`{"message":{"document":{"file_id":"d"}}}`:                          "file_1.pdf",
		`{"message":{"photo":[{"file_id":"p"}]}}`:                           "file_1.pdf",
		`{"message":{"voice":{"file_id":"v"}}}`:                             "voice.oga",
	} {
		p, _ := readTG(bot, decodeUpdate[tg.Update](t, update))
		if data, name, err := p.files[0].fetch(); err != nil || string(data) != "data" || name != want {
			t.Errorf("%s: %q named %q, %v; want %q", update, data, name, err, want)
		}
	}
}

// A platform that fails is asked again later and later, one that answers at once with nothing after a
// pause. Every update is read once: one that came while klax was away after the request that confirms it,
// and klax does not end in between.
func TestReceivePacesItself(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newTestDeliveryDaemon(&fakeTransport{})
		canEnd := func() bool {
			free := d.confirmed.TryLock()
			if free {
				d.confirmed.Unlock()
			}
			return free
		}
		ctx, cancel := context.WithCancel(t.Context())
		down := errors.New("down")
		answers := []struct {
			hold   time.Duration // asked for
			read   string        // by the request
			canEnd bool          // klax, while it is asked
			batch  []string
			err    error
			pause  time.Duration // before the next request
		}{
			{canEnd: true, err: down, pause: timing.RetryDelay(0)},
			{canEnd: true, err: down, pause: timing.RetryDelay(1)},
			{canEnd: true, batch: []string{"a", "b"}},
			{err: down, pause: timing.RetryDelay(0)},
			{batch: []string{"c"}},
			{read: "ab"},
			{hold: timing.PollHold, read: "abc", canEnd: true, pause: time.Second},
			{hold: timing.PollHold, read: "abc", canEnd: true, err: down, pause: timing.RetryDelay(0)},
			{hold: timing.PollHold, read: "abc", canEnd: true, batch: []string{"d"}},
		}
		var read string
		last, want := time.Now(), time.Duration(0)
		receive(ctx, d, "tg:7", time.Second, func(hold time.Duration) ([]string, error) {
			if got := time.Since(last); got != want {
				t.Errorf("asked again after %v, want %v (%d answers left)", got, want, len(answers))
			}
			a := answers[0]
			if hold != a.hold || read != a.read || canEnd() != a.canEnd {
				t.Errorf("asked to hold %v with %q read and klax free to end: %v; want %v, %q, %v (%d answers left)", hold, read, canEnd(), a.hold, a.read, a.canEnd, len(answers))
			}
			if answers = answers[1:]; len(answers) == 0 {
				cancel()
			}
			last, want = time.Now(), a.pause
			return a.batch, a.err
		}, func(u string) (posting, bool) {
			if missed := u < "d"; canEnd() == missed {
				t.Errorf("klax is free to end while it reads %q: %v", u, !missed)
			}
			read += u
			return posting{}, false
		})
		if read != "abcd" {
			t.Fatalf("read %q, want abcd", read)
		}
	})
}

// While klax is ending, messages are left to the messenger until they are stored.
func TestReceiveConfirmsNothingUnstoredWhileEnding(t *testing.T) {
	d := newTestDeliveryDaemon(&fakeTransport{})
	ctx, cancel := context.WithCancel(t.Context())
	var got []string
	receive(ctx, d, "tg:7", 0, func(hold time.Duration) ([]string, error) {
		got = append(got, fmt.Sprint("ask ", hold > 0))
		if d.draining {
			cancel()
			return nil, nil
		}
		d.draining = true
		return []string{"a"}, nil
	}, func(u string) (posting, bool) {
		got = append(got, "read "+u)
		return posting{}, false
	})
	if want := []string{"ask false", "read a", "ask true"}; !slices.Equal(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
}

// A messenger that has not heard klax confirm a message delivers it again. The same number from another
// bot is another message.
func TestRepeatedMessageIsTakenOnce(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	d := newTestDeliveryDaemon(&fakeTransport{})
	d.cfg = &config.Config{AllowedUsers: []int64{1}, VKAllowedUsers: []int{5}}
	d.groupChats = map[string]groupMode{"tg:-3": {cwd: "/tmp"}}
	d.draining = true // what is accepted is only stored
	d.runners = make(map[runnerKey]*sessionRunner)
	var err error
	if d.store, err = session.LoadStore(); err != nil {
		t.Fatal(err)
	}
	type message struct{ chatID, id string }
	deliver := func(account string, messages ...message) {
		ctx, cancel := context.WithCancel(t.Context())
		receive(ctx, d, account, 0, func(time.Duration) ([]message, error) {
			cancel()
			return messages, nil
		}, func(m message) (posting, bool) {
			return posting{chatID: m.chatID, sender: m.chatID, text: "кл, a", origin: inbound.Origin{Message: inbound.Message{ID: m.id}}}, true
		})
	}
	for range 2 {
		deliver("tg:7", message{"tg:1", "7"}, message{"tg:1", "8"}, message{"tg:-3", "7"}, message{"tg:-3", "8"})
	}
	deliver("tg:8", message{"tg:1", "7"})
	deliver("vk:7", message{"vk:5", "7"}, message{"vk:5", "0"}, message{"vk:5", "0"}) // VK does not number every message
	for chatID, want := range map[string]int{"tg:1": 3, "tg:-3": 2, "vk:5": 3} {
		turns, err := d.sessionStore(chatID, d.store.Active(chatID).KlaxID).InboundLog()
		if err != nil || len(turns) != want {
			t.Errorf("%s: %d messages taken, want %d (%v)", chatID, len(turns), want, err)
		}
	}
}

// A messenger that does not remember what a bot has taken is asked from where klax stopped, after a
// restart as well. The position belongs to the bot.
func TestReceivingGoesOnFromItsPosition(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	group, last := 7, 10 // the bot and its last update
	klax := func() channel {
		d := newTestDeliveryDaemon(nil)
		d.state = session.LoadState()
		return d.openVK("t")
	}
	// positions connects and returns where the first two requests start; one more update comes with each.
	positions := func(c channel) string {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var from []string
		http.DefaultTransport = tgInboundTransport(func(r *http.Request) (*http.Response, error) {
			if ts := r.URL.Query().Get("ts"); ts != "" {
				if from = append(from, ts); len(from) == 2 {
					cancel()
				}
				last++
			}
			body := fmt.Sprintf(`{"response":{"groups":[{"id":%d}],"server":"https://lp.test/","key":"k","ts":"%d"},"ts":"%[2]d"}`, group, last)
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		account, err := c.hello()
		if err != nil {
			t.Fatal(err)
		}
		c.run(ctx, account)
		return strings.Join(from, " ")
	}
	c := klax()
	for _, step := range []struct {
		name        string
		c           channel
		group, last int
		want        string
	}{
		{"a new bot", c, 7, 10, "10 11"},
		{"turned off and on", c, 7, 20, "12 21"},
		{"restarted", channel{}, 7, 30, "21 31"},
		{"another bot", channel{}, 8, 40, "40 41"},
	} {
		if group, last = step.group, step.last; step.c.run == nil {
			step.c = klax()
		}
		if got := positions(step.c); got != step.want {
			t.Errorf("%s: asked from %s, want %s", step.name, got, step.want)
		}
	}
}

// What is meant for a messenger that is not configured does not go to another one.
func TestUnconfiguredChannelGetsNothing(t *testing.T) {
	tp := &fakeTransport{}
	d := newTestDeliveryDaemon(tp)
	if _, err := d.performTransportOp(context.Background(), transportOp{fullChatID: "vk:5", text: "x", useDefault: true}); err == nil || tp.sendCalls != 0 {
		t.Fatalf("error %v, %d messages sent", err, tp.sendCalls)
	}
}

// Opening the daemon prepares every configured channel and brings stored state to its current place.
func TestOpenDaemon(t *testing.T) {
	seed := newTestDaemon(t)
	addSession(seed.store, "tg:1", "from telegram", "/tmp", session.ScopeDefaults{})
	addSession(seed.store, "mx:2", "from max", "/tmp", session.ScopeDefaults{})
	if err := seed.store.Save(); err != nil {
		t.Fatal(err)
	}
	quiet, thread := false, ym.EncodeThreadChatID("ym:0/0/g", 77)
	d, err := openDaemon(&config.Config{
		TelegramToken: "t", MaxToken: "t", VKToken: "t", YmToken: "t", UIListen: "127.0.0.1:0", DefaultBackend: "claude",
		Users:      []config.UserIdentity{{ID: "alice", TelegramID: 1, MaxID: 2, YmLogin: "Al@example.org", UIToken: "u"}},
		GroupChats: []config.GroupChat{{ID: "tg:-5", CWD: "/a", Verbose: &quiet}, {ID: thread, CWD: "/b"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range append([]string{uiPrefix}, messengers...) {
		if c, ok := d.channels[name]; !ok || c.Transport == nil || c.run == nil || (c.hello == nil) != (name == uiPrefix) {
			t.Fatalf("channel %s = %+v", name, c)
		}
	}
	for _, chatID := range []string{"tg:1", "mx:2", "ym:al@EXAMPLE.org", "ui:alice"} {
		if sk := d.sessionKey(chatID); sk != "user:alice" {
			t.Fatalf("%s is kept under %s", chatID, sk)
		}
	}
	if got := len(d.store.SessionsFor("user:alice")); got != 2 {
		t.Fatalf("%d sessions under the canonical user, want both", got)
	}
	if g, on := d.group("tg:-5"); !on || g != (groupMode{cwd: "/a"}) {
		t.Fatalf("group = %+v, %v", g, on)
	}
	if g, on := d.group(thread); !on || g != (groupMode{cwd: "/b", verbose: true}) {
		t.Fatalf("thread = %+v, %v", g, on)
	}
	saved, err := config.Load()
	if err != nil || len(saved.GroupChats) != 1 || saved.GroupChats[0].ID != "tg:-5" {
		t.Fatalf("groups left in the config = %+v, %v; want only the explicit one", saved, err)
	}

	newTestDaemon(t) // other directories
	if err := os.Chmod(session.StoreDir(), 0500); err != nil {
		t.Fatal(err)
	}
	if _, err := openDaemon(&config.Config{YmToken: "t", GroupChats: []config.GroupChat{{ID: thread}}}); err == nil {
		t.Fatal("started with a thread that could not be moved to its sessions")
	}
}
