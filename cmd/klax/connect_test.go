package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/PiDmitrius/klax/internal/config"
	"github.com/PiDmitrius/klax/internal/transport"
)

// messengerWith returns a daemon with one messenger whose handshake is `hello`, and the number of its
// polls that have begun and that go on.
func messengerWith(hello func() error) (d *daemon, begun, going *atomic.Int32) {
	begun, going = new(atomic.Int32), new(atomic.Int32)
	d = &daemon{disabled: map[string]bool{}, conns: map[string]*connection{}}
	d.channels = map[string]channel{"tg": {hello: func() (string, error) { return "tg:7", hello() }, run: func(ctx context.Context, account string) {
		if account != "tg:7" {
			return
		}
		begun.Add(1)
		going.Add(1)
		<-ctx.Done()
		going.Add(-1)
	}}}
	return d, begun, going
}

func (d *daemon) turn(name string, on bool) { // what /transports does
	if !on {
		d.disconnect(name)
		return
	}
	d.mu.Lock()
	delete(d.disabled, name)
	d.mu.Unlock()
	d.connect(name)
}

// One platform being down must not hold up anything else, and it is tried until it answers.
func TestConnectRetriesUntilThePlatformAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts atomic.Int32
		d, begun, _ := messengerWith(func() error {
			if attempts.Add(1) < 3 {
				return &transport.APIError{Platform: "tg", Code: 502, Description: "Bad Gateway"}
			}
			return nil
		})
		d.connect("tg")
		synctest.Wait()
		if attempts.Load() != 1 || begun.Load() != 0 {
			t.Fatalf("%d attempts, %d polls at once; want one and none", attempts.Load(), begun.Load())
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if attempts.Load() != 3 || begun.Load() != 1 {
			t.Fatalf("%d attempts, %d polls; want 3 and 1", attempts.Load(), begun.Load())
		}
		d.disconnect("tg")
	})
}

// The handshake DISCARDS the platform's pending updates, so re-running it against a transport that is
// already polling would eat live messages and move the bot's cursor under its own poll loop.
// `/transports on` for an already-enabled transport must therefore do nothing.
func TestConnectIsIdempotent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		shook := 0
		d, begun, _ := messengerWith(func() error { shook++; return nil })
		for range 3 {
			d.turn("tg", true)
			synctest.Wait()
		}
		if shook != 1 || begun.Load() != 1 {
			t.Fatalf("%d handshakes, %d polls; want one of each", shook, begun.Load())
		}
		d.disconnect("tg")
	})
}

// A permanent error abandons one transport's connection attempt, and enabling it tries again.
func TestConnectGivesUpOnAPermanentError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		d, begun, _ := messengerWith(func() error {
			attempts++
			return &transport.APIError{Platform: "tg", Code: 401, Description: "Unauthorized"}
		})
		for want := 1; want <= 2; want++ {
			d.turn("tg", true)
			time.Sleep(time.Hour)
			synctest.Wait()
			if attempts != want || begun.Load() != 0 {
				t.Fatalf("%d attempts, %d polls; want %d and none", attempts, begun.Load(), want)
			}
		}
	})
}

// `/transports off` holds whenever it comes: during an outage, a handshake or a poll. And `on` after
// it waits for what is still under way, or the two would take updates from each other.
func TestDisconnectEndsWhateverIsUnderWay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var down atomic.Bool
		down.Store(true)
		answer := make(chan struct{})
		shook := 0
		d, begun, going := messengerWith(func() error {
			shook++
			if down.Load() {
				return &transport.APIError{Platform: "tg", Code: 502, Description: "Bad Gateway"}
			}
			<-answer
			return nil
		})
		d.turn("tg", true)
		synctest.Wait()
		d.turn("tg", false) // during the outage
		time.Sleep(time.Hour)
		synctest.Wait()
		if shook != 1 {
			t.Fatalf("a transport turned off was tried %d times", shook)
		}
		down.Store(false)
		d.turn("tg", true)
		synctest.Wait()
		d.turn("tg", false) // during the handshake
		d.turn("tg", true)
		synctest.Wait()
		if shook != 2 {
			t.Fatalf("%d handshakes, the last two at once", shook)
		}
		answer <- struct{}{}
		synctest.Wait()
		if shook != 3 || begun.Load() != 0 {
			t.Fatalf("%d handshakes, %d polls; want the third one alone and no poll yet", shook, begun.Load())
		}
		answer <- struct{}{}
		synctest.Wait()
		if going.Load() != 1 {
			t.Fatal("a transport turned on again does not receive")
		}
		d.turn("tg", false) // while it receives
		d.connect("tg")
		synctest.Wait()
		if shook != 3 || begun.Load() != 1 || going.Load() != 0 {
			t.Fatalf("%d handshakes, %d polls begun, %d go on; want nothing new and one poll that has ended", shook, begun.Load(), going.Load())
		}
	})
}

// Fixtures here are synthetic and must stay synthetic: redaction matches on shape, not value.
func TestRedactSecretsStripsCredentials(t *testing.T) {
	const token = "1234567890:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	cases := []string{
		`Post "https://api.telegram.org/bot` + token + `/getUpdates": context deadline exceeded`,
		`Get "https://api.vk.com/method/groups.getById?access_token=` + token + `&v=5.199"`,
	}
	for _, in := range cases {
		out := redactSecrets(in)
		if strings.Contains(out, token) {
			t.Fatalf("token survived redaction:\n in=%q\nout=%q", in, out)
		}
		if !strings.Contains(out, "<redacted>") {
			t.Fatalf("redaction marker missing: %q", out)
		}
	}
	// The bot ID is public identity, not a credential, so it survives.
	if got := redactSecrets(`https://api.telegram.org/bot1234567890:` + strings.Repeat("A", 30) + `/getMe`); !strings.Contains(got, "bot1234567890:<redacted>") {
		t.Fatalf("bot id should survive redaction: %q", got)
	}

	// Ordinary text must be untouched.
	for _, plain := range []string{
		"tg API: Bad Gateway",
		"resolving bottlenecks in the read model",
		"robot arm token bucket refilled",
	} {
		if got := redactSecrets(plain); got != plain {
			t.Fatalf("redaction altered a clean message:\n in=%q\nout=%q", plain, got)
		}
	}
}

// Redaction lives on the logger's sink, so it holds for any call site.
func TestLogSinkRedactsWhateverIsWrittenThroughIt(t *testing.T) {
	var buf bytes.Buffer
	w := redactingWriter{w: &buf}
	lg := log.New(w, "klax: ", 0)

	const secret = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	lg.Printf(`tg: getUpdates error: Post "https://api.telegram.org/bot1234567890:%s/getUpdates": timeout`, secret)

	out := buf.String()
	if strings.Contains(out, secret) {
		t.Fatalf("secret reached the log sink: %q", out)
	}
	if !strings.Contains(out, "<redacted>") {
		t.Fatalf("nothing was redacted: %q", out)
	}
	// A short count reads as a write error to log.Output.
	n, err := w.Write([]byte("bot1234567890:" + secret + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := len("bot1234567890:" + secret + "\n"); n != want {
		t.Fatalf("Write reported %d bytes, want the caller's %d", n, want)
	}
}

// Nothing on the startup path may wait for the announcement: a send retries for up to sendTimeout
// per user against an unreachable platform.
func TestStartupAnnouncementDoesNotBlockStartup(t *testing.T) {
	blocked := make(chan struct{})
	defer close(blocked)
	d := newTestDeliveryDaemon(&blockingTransport{until: blocked})
	d.cfg = &config.Config{AllowedUsers: []int64{1}}
	d.disabled = map[string]bool{}

	// The production call itself must return; wrapping it in a goroutine here would test the wrapper.
	returned := make(chan struct{})
	go func() { d.announceStartup("klax обновился"); close(returned) }()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("the startup announcement blocked its caller")
	}

	// And the stand-in must really be blocking, or the assertion above is vacuous.
	stuck := make(chan struct{})
	go func() { d.notifyAllUsers("direct"); close(stuck) }()
	select {
	case <-stuck:
		t.Fatal("the stand-in transport did not block, so this test proves nothing")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestStartupAnnouncementLeavesUINoticeToState(t *testing.T) {
	sent := make(chan fakeSendCall, 1)
	tp := &fakeTransport{sendErrFn: func(call fakeSendCall) error {
		sent <- call
		return nil
	}}
	d := newTestDeliveryDaemon(tp)
	d.cfg = &config.Config{AllowedUsers: []int64{1}}
	d.uiHub = newUIHub()
	d.uiHub.userSync("alice")
	wake := d.uiHub.waitChan("alice")
	d.announceStartup("startup")
	select {
	case call := <-sent:
		if call.text != "startup" {
			t.Fatalf("startup text = %q", call.text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("startup announcement did not reach the messenger")
	}
	select {
	case <-wake:
		t.Fatal("startup announcement also emitted a UI notice")
	case <-time.After(100 * time.Millisecond):
	}
	seq := d.notifyAllUsers("restart")
	events, at, resync := d.uiHub.collect("alice", 0, roleRW)
	if resync || at != seq || len(events) != 1 || decodeEvent(t, events[0]).Notice != "restart" {
		t.Fatalf("restart notice: n=%d at=%d seq=%d resync=%v", len(events), at, seq, resync)
	}
}

// blockingTransport stands in for an unreachable platform.
type blockingTransport struct {
	fakeTransport
	until <-chan struct{}
}

func (b *blockingTransport) SendMessageReturnID(chatID, text, replyTo, format string) (string, error) {
	<-b.until
	return "", nil
}

func (b *blockingTransport) SendMessage(chatID, text, replyTo, format string) error {
	<-b.until
	return nil
}

func TestIsPermanentStartupErrorTreatsGatewayFailuresAsTransient(t *testing.T) {
	transient := []error{
		&transport.APIError{Platform: "tg", Code: 502, Description: "Bad Gateway"},
		&transport.APIError{Platform: "tg", Code: 429, Description: "Too Many Requests"},
		&transport.APIError{Platform: "tg", Code: 500, Description: "Internal Server Error"},
		errors.New("context deadline exceeded"),
	}
	for _, err := range transient {
		if isPermanentStartupError(err) {
			t.Fatalf("%v classified permanent: the transport would be abandoned during an outage", err)
		}
	}
	if !isPermanentStartupError(&transport.APIError{Platform: "tg", Code: 401, Description: "Unauthorized"}) {
		t.Fatal("401 must be permanent")
	}
}
