// Package max provides a minimal MAX (max.ru) Bot API client.
// Uses long-polling for updates and REST for sending messages.
package max

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/PiDmitrius/klax/internal/httpclient"
	"github.com/PiDmitrius/klax/internal/transport"
)

const apiBase = "https://platform-api2.max.ru"

type Bot struct {
	token  string
	client *http.Client
	// Position is where the next update is expected, "" when that is not known. MAX keeps none itself.
	Position string
}

func New(token string) *Bot {
	return &Bot{
		token:  token,
		client: newMaxHTTPClient(),
	}
}

// --- Types ---

type User struct {
	UserID   int64  `json:"user_id"`
	Name     string `json:"name"`
	Username string `json:"username"`
}

type Recipient struct {
	ChatID   int64  `json:"chat_id,omitempty"`
	ChatType string `json:"chat_type,omitempty"`
	UserID   int64  `json:"user_id,omitempty"`
}

type MessageBody struct {
	Mid            string            `json:"mid"`
	Seq            int64             `json:"seq"`
	Text           string            `json:"text"`
	RawAttachments []json.RawMessage `json:"attachments"`
}

// AttachmentType identifies the kind of attachment.
type AttachmentType struct {
	Type string `json:"type"`
}

type PhotoAttachment struct {
	AttachmentType
	Payload struct {
		URL string `json:"url"`
	} `json:"payload"`
}

type FileAttachment struct {
	AttachmentType
	Payload struct {
		URL string `json:"url"`
	} `json:"payload"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
}

// Attachment represents a parsed incoming attachment with a download URL and filename.
type Attachment struct {
	Type     string // "photo", "file", "video", "audio"
	URL      string
	Filename string
}

// ParseAttachments parses the raw attachments into typed Attachment structs.
func (mb *MessageBody) ParseAttachments() []Attachment {
	var result []Attachment
	for _, raw := range mb.RawAttachments {
		var base AttachmentType
		if json.Unmarshal(raw, &base) != nil {
			continue
		}
		switch base.Type {
		case "image":
			var a PhotoAttachment
			if json.Unmarshal(raw, &a) == nil && a.Payload.URL != "" {
				result = append(result, Attachment{Type: "photo", URL: a.Payload.URL, Filename: "photo.jpg"})
			}
		case "file":
			var a FileAttachment
			if json.Unmarshal(raw, &a) == nil && a.Payload.URL != "" {
				name := a.Filename
				if name == "" {
					name = "file"
				}
				result = append(result, Attachment{Type: "file", URL: a.Payload.URL, Filename: name})
			}
		case "video":
			var a struct {
				AttachmentType
				Payload struct {
					URL string `json:"url"`
				} `json:"payload"`
			}
			if json.Unmarshal(raw, &a) == nil && a.Payload.URL != "" {
				result = append(result, Attachment{Type: "video", URL: a.Payload.URL, Filename: "video.mp4"})
			}
		case "audio":
			var a struct {
				AttachmentType
				Payload struct {
					URL string `json:"url"`
				} `json:"payload"`
			}
			if json.Unmarshal(raw, &a) == nil && a.Payload.URL != "" {
				result = append(result, Attachment{Type: "audio", URL: a.Payload.URL, Filename: "audio.mp3"})
			}
		}
	}
	return result
}

type Message struct {
	Sender    User        `json:"sender"`
	Recipient Recipient   `json:"recipient"`
	Timestamp int64       `json:"timestamp"`
	Body      MessageBody `json:"body"`
}

type Update struct {
	UpdateType string  `json:"update_type"`
	Timestamp  int64   `json:"timestamp"`
	Message    Message `json:"message"`
}

type updatesResp struct {
	Updates transport.Updates[Update] `json:"updates"`
	Marker  json.Number               `json:"marker"`
}

type sentMessage struct {
	Message struct {
		Body struct {
			Mid string `json:"mid"`
		} `json:"body"`
	} `json:"message"`
}

// --- API helpers ---

func httpError(code int, desc string) *transport.APIError {
	return &transport.APIError{
		Platform:    "max",
		Code:        code,
		Description: desc,
	}
}

func (b *Bot) request(method, path string, body io.Reader) (*http.Response, error) {
	return b.requestWithClient(b.client, method, path, body)
}

func (b *Bot) requestWithClient(client *http.Client, method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(method, apiBase+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", b.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return client.Do(req)
}

// GetMe validates the bot token.
func (b *Bot) GetMe() (*User, error) {
	resp, err := b.request("GET", "/me", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		data, _ := io.ReadAll(resp.Body)
		return nil, httpError(resp.StatusCode, "GET /me: "+string(data))
	}
	var u User
	return &u, json.NewDecoder(resp.Body).Decode(&u)
}

// GetUpdates returns the updates from Position on, waiting for them up to hold, and moves it past them.
func (b *Bot) GetUpdates(hold time.Duration) ([]Update, error) {
	path := "/updates?timeout=" + strconv.Itoa(int(hold.Seconds())) + "&types=message_created"
	if b.Position != "" {
		path += "&marker=" + b.Position
	}
	resp, err := b.requestWithClient(httpclient.Poll(b.client, hold), "GET", path, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == http.StatusBadRequest {
			b.Position = "" // one that MAX refuses would be refused for ever
		}
		return nil, httpError(resp.StatusCode, "GET /updates: "+string(data))
	}
	var r updatesResp
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}
	// Asked from no position for what is there already, MAX answers with the last update, taken or not.
	if b.Position == "" && hold == 0 {
		r.Updates = nil
	}
	b.Position = cmp.Or(r.Marker.String(), b.Position)
	return r.Updates, nil
}

// SendMessage sends a text message. For DM use userID>0, chatID=0. For group use chatID.
func (b *Bot) SendMessage(chatID, text, replyTo, format string) error {
	_, err := b.sendMsg(chatID, text, replyTo, format)
	return err
}

// SendMessageReturnID sends a message and returns its mid.
func (b *Bot) SendMessageReturnID(chatID, text, replyTo, format string) (string, error) {
	return b.sendMsg(chatID, text, replyTo, format)
}

func (b *Bot) sendMsg(chatID, text, replyTo, format string) (string, error) {
	payload := map[string]interface{}{
		"text": text,
	}
	if format == "markdown" || format == "html" {
		payload["format"] = format
	}
	if replyTo != "" {
		payload["link"] = map[string]string{
			"type": "reply",
			"mid":  replyTo,
		}
	}
	body, _ := json.Marshal(payload)

	// Positive IDs are user IDs (DMs), negative are chat IDs (groups).
	var query string
	if id, err := strconv.ParseInt(chatID, 10, 64); err == nil && id > 0 {
		query = "/messages?user_id=" + chatID
	} else {
		query = "/messages?chat_id=" + chatID
	}
	resp, err := b.request("POST", query, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		data, _ := io.ReadAll(resp.Body)
		return "", httpError(resp.StatusCode, "POST /messages: "+string(data))
	}
	var msg sentMessage
	if err := json.NewDecoder(resp.Body).Decode(&msg); err != nil {
		return "", err
	}
	return msg.Message.Body.Mid, nil
}

// DownloadURL downloads a file from a direct URL (from attachment payload).
func (b *Bot) DownloadURL(url string) ([]byte, error) {
	resp, err := httpclient.GetDownload(b.client, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, httpError(resp.StatusCode, resp.Status)
	}
	return io.ReadAll(resp.Body)
}

// EditMessage edits an existing message by mid. replyTo is unused — MAX's
// edit is a dedicated endpoint that never touches the reply relationship.
func (b *Bot) EditMessage(chatID, messageID, text, replyTo, format string) error {
	payload := map[string]interface{}{
		"text": text,
	}
	if format == "markdown" || format == "html" {
		payload["format"] = format
	}
	body, _ := json.Marshal(payload)
	resp, err := b.request("PUT", "/messages?message_id="+messageID, bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return httpError(resp.StatusCode, "PUT /messages: "+string(data))
	}
	var answer struct {
		Success any `json:"success"` // false, or "false", when the edit is refused
	}
	if _ = json.Unmarshal(data, &answer); fmt.Sprint(answer.Success) == "false" {
		return httpError(http.StatusBadRequest, "PUT /messages: "+string(data))
	}
	return nil
}
