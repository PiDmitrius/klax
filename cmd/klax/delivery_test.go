package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/PiDmitrius/klax/internal/config"
	"github.com/PiDmitrius/klax/internal/transport"
)

func TestSplitMessageHTMLKeepsTagsBalanced(t *testing.T) {
	text := strings.Repeat(`<b>bold text</b> <i>italic text</i> <a href="https://example.com">link</a>`+"\n", 12)
	chunks := splitMessage(text, 120, "html")
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	for i, chunk := range chunks {
		if len(chunk) > 120 {
			t.Fatalf("chunk %d too large: %d", i, len(chunk))
		}
		if err := validateHTMLNesting(chunk); err != nil {
			t.Fatalf("chunk %d invalid html nesting: %v\n%s", i, err, chunk)
		}
	}
}

func TestSplitMessageHTMLPreservesVisibleText(t *testing.T) {
	text := "<b>" + strings.Repeat("hello world ", 30) + "</b>"
	chunks := splitMessage(text, 64, "html")
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}

	var rebuilt strings.Builder
	for _, chunk := range chunks {
		rebuilt.WriteString(stripHTML(chunk))
	}
	if rebuilt.String() != stripHTML(text) {
		t.Fatalf("visible text mismatch after split")
	}
}

func TestSplitMessagePreservesUTF8Runes(t *testing.T) {
	text := strings.Repeat("обновлён ", 40)
	chunks := splitMessage(text, 17, "")
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}

	var rebuilt strings.Builder
	for i, chunk := range chunks {
		if !utf8.ValidString(chunk) {
			t.Fatalf("chunk %d is not valid utf-8: %q", i, chunk)
		}
		rebuilt.WriteString(chunk)
	}
	if rebuilt.String() != text {
		t.Fatalf("text mismatch after utf-8 split")
	}
}

func TestSplitMessageHTMLPreservesUTF8Runes(t *testing.T) {
	text := "<b>" + strings.Repeat("обновлён ", 30) + "</b>"
	chunks := splitMessage(text, 23, "html")
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}

	var rebuilt strings.Builder
	for i, chunk := range chunks {
		if !utf8.ValidString(chunk) {
			t.Fatalf("chunk %d is not valid utf-8: %q", i, chunk)
		}
		if err := validateHTMLNesting(chunk); err != nil {
			t.Fatalf("chunk %d invalid html nesting: %v\n%s", i, err, chunk)
		}
		rebuilt.WriteString(stripHTML(chunk))
	}
	if rebuilt.String() != stripHTML(text) {
		t.Fatalf("visible text mismatch after html utf-8 split")
	}
}

func TestSplitMessageIgnoresEarlyNewline(t *testing.T) {
	text := "Коротко.\n\n" + strings.Repeat("длинный блок ", 30)
	chunks := splitMessage(text, 120, "")
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	if len(chunks[0]) < 90 {
		t.Fatalf("first chunk split too early: len=%d text=%q", len(chunks[0]), chunks[0])
	}
}

func TestSplitMessageHTMLIgnoresEarlyNewline(t *testing.T) {
	text := "Коротко.\n\n" + strings.Repeat("длинный блок ", 30)
	chunks := splitMessage(text, 120, "html")
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	if len(chunks[0]) < 90 {
		t.Fatalf("first chunk split too early: len=%d text=%q", len(chunks[0]), chunks[0])
	}
	for i, chunk := range chunks {
		if err := validateHTMLNesting(chunk); err != nil {
			t.Fatalf("chunk %d invalid html nesting: %v\n%s", i, err, chunk)
		}
	}
}

func validateHTMLNesting(text string) error {
	var stack []string
	for i := 0; i < len(text); {
		if text[i] != '<' {
			i++
			continue
		}
		end := strings.IndexByte(text[i:], '>')
		if end == -1 {
			return &testError{"unterminated tag"}
		}
		tag := text[i : i+end+1]
		name, closing, selfClosing, ok := parseHTMLTag(tag)
		if !ok {
			i += end + 1
			continue
		}
		if selfClosing {
			i += end + 1
			continue
		}
		if closing {
			if len(stack) == 0 || stack[len(stack)-1] != name {
				return &testError{"unexpected closing tag"}
			}
			stack = stack[:len(stack)-1]
		} else {
			stack = append(stack, name)
		}
		i += end + 1
	}
	if len(stack) != 0 {
		return &testError{"unclosed tags"}
	}
	return nil
}

type testError struct{ msg string }

func (e *testError) Error() string { return e.msg }

type fakeSendCall struct {
	chatID  string
	text    string
	replyTo string
	format  string
}

type fakeEditCall struct {
	chatID  string
	message string
	text    string
	replyTo string
	format  string
}

type fakeTransport struct {
	sendIDs   []string
	sendCalls int
	editCalls int
	editErr   error
	onEdit    func(call fakeEditCall)
	sendErrFn func(call fakeSendCall) error
	sendLog   []fakeSendCall
	editLog   []fakeEditCall
	lastEdit  struct {
		chatID  string
		message string
		text    string
		replyTo string
		format  string
	}
}

func (f *fakeTransport) SendMessage(chatID, text, replyTo, format string) error {
	call := fakeSendCall{chatID: chatID, text: text, replyTo: replyTo, format: format}
	f.sendCalls++
	f.sendLog = append(f.sendLog, call)
	if f.sendErrFn != nil {
		return f.sendErrFn(call)
	}
	return nil
}

func (f *fakeTransport) SendMessageReturnID(chatID, text, replyTo, format string) (string, error) {
	call := fakeSendCall{chatID: chatID, text: text, replyTo: replyTo, format: format}
	f.sendCalls++
	f.sendLog = append(f.sendLog, call)
	if f.sendErrFn != nil {
		if err := f.sendErrFn(call); err != nil {
			return "", err
		}
	}
	if len(f.sendIDs) == 0 {
		return "generated-id", nil
	}
	id := f.sendIDs[0]
	f.sendIDs = f.sendIDs[1:]
	return id, nil
}

func (f *fakeTransport) EditMessage(chatID, messageID, text, replyTo, format string) error {
	call := fakeEditCall{chatID: chatID, message: messageID, text: text, replyTo: replyTo, format: format}
	f.editCalls++
	f.editLog = append(f.editLog, call)
	if f.onEdit != nil {
		f.onEdit(call)
	}
	f.lastEdit.chatID = chatID
	f.lastEdit.message = messageID
	f.lastEdit.text = text
	f.lastEdit.replyTo = replyTo
	f.lastEdit.format = format
	if f.editErr != nil && format != "" {
		return f.editErr
	}
	return nil
}

func newTestDeliveryDaemon(tp transport.Transport) *daemon {
	return &daemon{
		cfg:        &config.Config{},
		channels:   map[string]channel{"tg": {Transport: tp, format: "html"}},
		sendPause:  make(map[string]time.Time),
		sendFails:  make(map[string]int),
		chatEvents: make(map[string]uint64),
	}
}

func TestTryEditTreatsNotModifiedAsSuccess(t *testing.T) {
	tp := &fakeTransport{
		editErr: &transport.APIError{Platform: "tg", Code: 400, Description: "message is not modified"},
	}
	if err := tryEdit(context.Background(), tp, "chat", "msg", "same", "", "html"); err != nil {
		t.Fatalf("expected not modified to be ignored, got %v", err)
	}
	if tp.editCalls != 1 {
		t.Fatalf("expected one edit call, got %d", tp.editCalls)
	}
}

func TestTryEditFallsBackToPlainFormat(t *testing.T) {
	tp := &fakeTransport{
		editErr: &transport.APIError{Platform: "tg", Code: 400, Description: "bad format"},
	}
	err := tryEdit(context.Background(), tp, "chat", "msg", "<b>hello</b>", "", "html")
	if err != nil {
		t.Fatalf("expected plain fallback to succeed, got %v", err)
	}
	if tp.editCalls != 2 {
		t.Fatalf("expected formatted edit and plain fallback, got %d calls", tp.editCalls)
	}
	if tp.lastEdit.format != "" {
		t.Fatalf("expected last edit to use plain format, got %q", tp.lastEdit.format)
	}
}

func TestTrySendDropsReplyToWhenTargetGone(t *testing.T) {
	tp := &fakeTransport{
		sendErrFn: func(call fakeSendCall) error {
			if call.replyTo != "" {
				return &transport.APIError{Platform: "tg", Code: 400, Description: "Bad Request: message to be replied not found"}
			}
			return nil
		},
	}
	if err := trySend(context.Background(), tp, "chat", "missing-msg", "hello", "html"); err != nil {
		t.Fatalf("expected reply fallback to succeed, got %v", err)
	}
	if len(tp.sendLog) != 2 {
		t.Fatalf("expected initial send + reply-less retry, got %d calls: %+v", len(tp.sendLog), tp.sendLog)
	}
	if tp.sendLog[0].replyTo != "missing-msg" {
		t.Fatalf("expected first send to include reply, got %q", tp.sendLog[0].replyTo)
	}
	if tp.sendLog[1].replyTo != "" {
		t.Fatalf("expected fallback send without reply, got %q", tp.sendLog[1].replyTo)
	}
	if tp.sendLog[1].format != "html" {
		t.Fatalf("expected fallback to keep original format, got %q", tp.sendLog[1].format)
	}
}

func TestTrySendReturnIDDropsReplyToWhenTargetGone(t *testing.T) {
	tp := &fakeTransport{
		sendIDs: []string{"new-id"},
		sendErrFn: func(call fakeSendCall) error {
			if call.replyTo != "" {
				return &transport.APIError{Platform: "tg", Code: 400, Description: "Bad Request: message to be replied not found"}
			}
			return nil
		},
	}
	id, err := trySendReturnID(context.Background(), tp, "chat", "missing-msg", "hello", "html")
	if err != nil {
		t.Fatalf("expected reply fallback to succeed, got %v", err)
	}
	if id != "new-id" {
		t.Fatalf("expected new-id from successful fallback, got %q", id)
	}
	if len(tp.sendLog) != 2 {
		t.Fatalf("expected initial + fallback send, got %d", len(tp.sendLog))
	}
	if tp.sendLog[1].replyTo != "" {
		t.Fatalf("expected fallback without reply, got %q", tp.sendLog[1].replyTo)
	}
}

func TestTrySendKeepsReplyToOnUnrelatedError(t *testing.T) {
	tp := &fakeTransport{
		sendErrFn: func(call fakeSendCall) error {
			if call.format != "" {
				return &transport.APIError{Platform: "tg", Code: 400, Description: "Bad Request: can't parse entities"}
			}
			return nil
		},
	}
	if err := trySend(context.Background(), tp, "chat", "msg-1", "<b>hi</b>", "html"); err != nil {
		t.Fatalf("expected plain fallback to succeed, got %v", err)
	}
	if len(tp.sendLog) != 2 {
		t.Fatalf("expected formatted + plain retry, got %d", len(tp.sendLog))
	}
	for i, call := range tp.sendLog {
		if call.replyTo != "msg-1" {
			t.Fatalf("expected reply preserved on unrelated error, call %d got %q", i, call.replyTo)
		}
	}
}

func TestSyncMessageChainSkipsCachedEdits(t *testing.T) {
	tp := &fakeTransport{}
	d := newTestDeliveryDaemon(tp)
	ctx := context.Background()
	chain := newMessageChain()

	chain, err := d.syncMessageChain(ctx, "tg:1", "", chain, "hello", "html")
	if err != nil {
		t.Fatalf("first sync failed: %v", err)
	}
	if len(chain.ids) != 1 || chain.ids[0] == "" {
		t.Fatalf("expected one message id, got %v", chain.ids)
	}
	if tp.sendCalls != 1 {
		t.Fatalf("expected one send call, got %d", tp.sendCalls)
	}

	_, err = d.syncMessageChain(ctx, "tg:1", "", chain, "hello", "html")
	if err != nil {
		t.Fatalf("second sync failed: %v", err)
	}
	if tp.editCalls != 0 {
		t.Fatalf("expected cached sync to skip edits, got %d edit calls", tp.editCalls)
	}
}

func TestSyncMessageChainResendsReplyToOnEdit(t *testing.T) {
	tp := &fakeTransport{}
	d := newTestDeliveryDaemon(tp)
	ctx := context.Background()
	chain := newMessageChain()

	chain, err := d.syncMessageChain(ctx, "tg:1", "user-msg-1", chain, "hello", "html")
	if err != nil {
		t.Fatalf("first sync failed: %v", err)
	}
	if tp.sendLog[0].replyTo != "user-msg-1" {
		t.Fatalf("expected first send to carry replyTo, got %+v", tp.sendLog[0])
	}

	// Editing the same message (e.g. progress placeholder -> final answer)
	// must resend the original replyTo: ym's "edit" is the same sendText
	// call used to send, and silently drops the reply link if it's omitted.
	if _, err = d.syncMessageChain(ctx, "tg:1", "user-msg-1", chain, "hello, edited", "html"); err != nil {
		t.Fatalf("edit sync failed: %v", err)
	}
	if tp.editCalls != 1 {
		t.Fatalf("expected one edit call, got %d", tp.editCalls)
	}
	if tp.lastEdit.replyTo != "user-msg-1" {
		t.Fatalf("edit should resend the original replyTo, got %q", tp.lastEdit.replyTo)
	}
}

func TestSyncMessageChainKeepsFollowupChunkUnrepliedWithoutGap(t *testing.T) {
	tp := &fakeTransport{sendIDs: []string{"first", "second"}}
	d := newTestDeliveryDaemon(tp)
	ctx := context.Background()

	chain, err := d.syncMessageChain(ctx, "tg:1", "user-msg", nil, "hello", "html")
	if err != nil {
		t.Fatalf("first sync failed: %v", err)
	}
	if len(tp.sendLog) != 1 || tp.sendLog[0].replyTo != "user-msg" {
		t.Fatalf("expected first chunk to reply to user, got %+v", tp.sendLog)
	}

	longText := strings.Repeat("chunk ", 900)
	_, err = d.syncMessageChain(ctx, "tg:1", "user-msg", chain, longText, "html")
	if err != nil {
		t.Fatalf("second sync failed: %v", err)
	}
	if len(tp.sendLog) < 2 {
		t.Fatalf("expected second send for appended chunk, got %d sends", len(tp.sendLog))
	}
	if got := tp.sendLog[1].replyTo; got != "" {
		t.Fatalf("expected appended chunk without reply after contiguous flow, got %q", got)
	}
}

func TestSyncMessageChainRepliesAfterInboundGap(t *testing.T) {
	tp := &fakeTransport{sendIDs: []string{"first", "second"}}
	d := newTestDeliveryDaemon(tp)
	ctx := context.Background()

	chain, err := d.syncMessageChain(ctx, "tg:1", "user-msg", nil, "hello", "html")
	if err != nil {
		t.Fatalf("first sync failed: %v", err)
	}

	d.bumpChatActivity("tg:1")

	longText := strings.Repeat("chunk ", 900)
	_, err = d.syncMessageChain(ctx, "tg:1", "user-msg", chain, longText, "html")
	if err != nil {
		t.Fatalf("second sync failed: %v", err)
	}
	if len(tp.sendLog) < 2 {
		t.Fatalf("expected second send for appended chunk, got %d sends", len(tp.sendLog))
	}
	if got := tp.sendLog[1].replyTo; got != "user-msg" {
		t.Fatalf("expected appended chunk to reply after gap, got %q", got)
	}
}

func TestSyncMessageChainResendsReplyToOnEditAfterGapAppend(t *testing.T) {
	tp := &fakeTransport{sendIDs: []string{"first", "second"}}
	d := newTestDeliveryDaemon(tp)
	ctx := context.Background()

	chain, err := d.syncMessageChainChunks(ctx, "tg:1", "user-msg", nil, []string{"chunk one"}, "html")
	if err != nil {
		t.Fatalf("first sync failed: %v", err)
	}

	d.bumpChatActivity("tg:1")

	chain, err = d.syncMessageChainChunks(ctx, "tg:1", "user-msg", chain, []string{"chunk one", "chunk two"}, "html")
	if err != nil {
		t.Fatalf("second sync failed: %v", err)
	}
	if len(chain.ids) != 2 {
		t.Fatalf("expected exactly 2 chain ids, got %v", chain.ids)
	}
	if chain.replyTos[chain.ids[1]] != "user-msg" {
		t.Fatalf("expected the gap-appended second chunk to be recorded as a reply, got %+v", chain.replyTos)
	}

	// Edit both chunks (different content so neither hits the cache) — the
	// second chunk was created as a reply too (append-after-gap), not just
	// the first, so its edit must resend replyTo just the same.
	if _, err = d.syncMessageChainChunks(ctx, "tg:1", "user-msg", chain, []string{"chunk one edited", "chunk two edited"}, "html"); err != nil {
		t.Fatalf("third sync failed: %v", err)
	}
	if tp.editCalls != 2 {
		t.Fatalf("expected 2 edit calls, got %d", tp.editCalls)
	}
	for _, call := range tp.editLog {
		if call.replyTo != "user-msg" {
			t.Errorf("edit of message %q lost replyTo, got %q", call.message, call.replyTo)
		}
	}
}

func TestSyncMessageChainDoesNotReplyForAppendedChunkWhenReusingExistingMessageWithoutGap(t *testing.T) {
	tp := &fakeTransport{sendIDs: []string{"second"}}
	d := newTestDeliveryDaemon(tp)
	d.chatEvents["tg:1"] = 3
	ctx := context.Background()

	chain := newMessageChain("queued")
	chain.anchorReplyTo = "user-msg"
	chain.lastCreateActivity = 3

	longText := strings.Repeat("chunk ", 900)
	_, err := d.syncMessageChain(ctx, "tg:1", "user-msg", chain, longText, "html")
	if err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	if len(tp.sendLog) == 0 {
		t.Fatal("expected appended sends, got none")
	}
	for i, call := range tp.sendLog {
		if call.replyTo != "" {
			t.Fatalf("expected appended chunk %d without reply when no gap happened, got %q", i, call.replyTo)
		}
	}
}

// countFences reports how many lines are a ``` fence marker (with or without
// a language tag) — used to assert each chunk's fences are balanced (even
// count) rather than one chunk ending mid-block.
func countFences(chunk string) int {
	n := 0
	for _, line := range strings.Split(chunk, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			n++
		}
	}
	return n
}

func TestSplitMessagePlainKeepsFenceBalanced(t *testing.T) {
	var lines []string
	for i := 0; i < 40; i++ {
		lines = append(lines, strings.Repeat("x", 10)+" line")
	}
	text := "Ответ:\n```go\n" + strings.Join(lines, "\n") + "\n```\nхвост"
	chunks := splitMessage(text, 100, "")
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	for i, chunk := range chunks {
		if len(chunk) > 100 {
			t.Fatalf("chunk %d too large: %d bytes", i, len(chunk))
		}
		if n := countFences(chunk); n%2 != 0 {
			t.Fatalf("chunk %d has unbalanced fence markers (%d): %q", i, n, chunk)
		}
	}
	// The code content must survive the split (modulo the reopened ``` markers).
	var rebuilt strings.Builder
	for _, chunk := range chunks {
		for _, line := range strings.Split(chunk, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				continue
			}
			rebuilt.WriteString(line)
			rebuilt.WriteString("\n")
		}
	}
	for _, l := range lines {
		if !strings.Contains(rebuilt.String(), l) {
			t.Fatalf("lost code line %q after split", l)
		}
	}
}

func TestSplitMessagePlainOversizedLineInsideFenceStaysBalanced(t *testing.T) {
	huge := strings.Repeat("x", 3000)
	text := "```\n" + huge + "\n```"
	limit := 2048
	chunks := splitMessage(text, limit, "")
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	// maxMessageLen is a soft one-message target, not a hard API ceiling
	// (real platform limits sit well above it) — a chunk may overshoot it by
	// the reopened fence marker's own size (see splitPlainFencedMessage), so
	// this only guards against something unbounded, not the deliberate slack.
	const overshootBudget = 32
	for i, chunk := range chunks {
		if len(chunk) > limit+overshootBudget {
			t.Fatalf("chunk %d way over budget: %d bytes", i, len(chunk))
		}
		if n := countFences(chunk); n%2 != 0 {
			t.Fatalf("chunk %d has unbalanced fence markers (%d): %q", i, n, chunk)
		}
	}
	var rebuilt strings.Builder
	for _, chunk := range chunks {
		for _, line := range strings.Split(chunk, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				continue
			}
			rebuilt.WriteString(line)
		}
	}
	if rebuilt.String() != huge {
		t.Fatalf("oversized line corrupted after split: got %d chars, want %d", len(rebuilt.String()), len(huge))
	}
}

func TestSplitMessagePlainShortFenceStaysWhole(t *testing.T) {
	text := "before\n```go\nfmt.Println(1)\n```\nafter"
	chunks := splitMessage(text, 2048, "")
	if len(chunks) != 1 || chunks[0] != text {
		t.Fatalf("short fenced text should pass through unchanged, got %q", chunks)
	}
}

func TestSplitMessagePlainNoFenceUsesFastPath(t *testing.T) {
	text := strings.Repeat("no code here ", 30)
	chunks := splitMessage(text, 50, "")
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	var rebuilt strings.Builder
	for _, c := range chunks {
		rebuilt.WriteString(c)
	}
	// splitPlainMessage skips the newline it split on — none exists here, so
	// a straight concatenation must reproduce the source exactly.
	if rebuilt.String() != text {
		t.Fatalf("text mismatch after fence-free split")
	}
}

func TestRetryWaitHonorsPlatformDelay(t *testing.T) {
	if got := retryWait(&transport.APIError{Code: 429, RetryAfter: 12}, 625*time.Millisecond); got != 12*time.Second {
		t.Fatalf("platform retry delay: %v", got)
	}
	if got := retryWait(errors.New("offline"), 625*time.Millisecond); got != 625*time.Millisecond {
		t.Fatalf("network retry delay: %v", got)
	}
}

// pickyTransport refuses to edit one message and is out of reach while down is set.
type pickyTransport struct {
	mu   sync.Mutex
	gone string
	down bool
	log  []string
	lost []string // what it was asked while down
}

func (p *pickyTransport) do(op string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down {
		p.lost = append(p.lost, op)
		return "", errors.New("network is unreachable")
	}
	if p.gone != "" && strings.HasPrefix(op, "edit "+p.gone) {
		return "", &transport.APIError{Platform: "tg", Code: 400, Description: "Bad Request: message to edit not found"}
	}
	p.log = append(p.log, op)
	return fmt.Sprintf("m%d", len(p.log)), nil
}

func (p *pickyTransport) SendMessage(_, text, replyTo, _ string) error {
	_, err := p.do("send " + text + " to " + replyTo)
	return err
}

func (p *pickyTransport) SendMessageReturnID(_, text, replyTo, _ string) (string, error) {
	return p.do("send " + text + " to " + replyTo)
}

func (p *pickyTransport) EditMessage(_, id, text, _, _ string) error {
	_, err := p.do("edit " + id + " " + text)
	return err
}

func (p *pickyTransport) told() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.log, "|")
}

// A message that was deleted in the chat is replaced, and the turn goes on in the new one.
func TestAnswerReplacesAMessageThatCannotBeEdited(t *testing.T) {
	tp := &pickyTransport{gone: "progress"}
	d := newTestDeliveryDaemon(tp)
	chain := newMessageChain("progress", "second")
	for _, text := range []string{"step", "answer"} {
		var err error
		if chain, err = d.syncMessageChainChunks(context.Background(), "tg:1", "question", chain, []string{text, text + " 2"}, ""); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := tp.told(), "send step to question|edit second step 2|edit m1 answer|edit second answer 2"; got != want {
		t.Fatalf("messenger was told %q, want %q", got, want)
	}
}

// A messenger that is out of reach gets the answer once it is back; the session does not wait for it.
func TestAnswerArrivesAfterAnOutage(t *testing.T) {
	saved := sendTimeout
	sendTimeout = 20 * time.Millisecond
	t.Cleanup(func() { sendTimeout = saved })
	tp := &pickyTransport{down: true}
	d := newTestDeliveryDaemon(tp)
	if _, err := d.syncMessageChainChunks(context.Background(), "tg:1", "question", newMessageChain("progress"), []string{"step"}, ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("progress during the outage: %v", err)
	}
	soon(t, func() {
		d.deliverOutcome("tg:1", "question", newMessageChain("progress"), []string{"answer", "the rest"}, "html")
	})
	time.Sleep(5 * sendTimeout)
	tp.mu.Lock()
	tp.down = false
	tp.mu.Unlock()
	want := "edit progress answer|send the rest to "
	for until := time.Now().Add(5 * time.Second); tp.told() != want; time.Sleep(time.Millisecond) {
		if time.Now().After(until) {
			t.Fatalf("messenger was told %q, want %q", tp.told(), want)
		}
	}
	for _, op := range tp.lost {
		if !strings.HasPrefix(op, "edit progress ") {
			t.Fatalf("an outage is no refusal, yet the chat was to read %q", op)
		}
	}
}
