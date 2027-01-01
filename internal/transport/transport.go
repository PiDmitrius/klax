// Package transport defines the messenger abstraction for klax.
package transport

import (
	"encoding/json"
	"log"
)

// Transport is the interface that messenger backends implement.
type Transport interface {
	// SendMessage sends text to a chat. Returns error.
	SendMessage(chatID, text, replyTo, format string) error
	// SendMessageReturnID sends text and returns the message ID.
	SendMessageReturnID(chatID, text, replyTo, format string) (string, error)
	// EditMessage edits an existing message. replyTo is the reply target used
	// when the message was first created; tg/mx/vk ignore it (their edit
	// never touches the reply relationship), but ym's "edit" is the same
	// sendText call used to send — it must resend reply_message_id on every
	// edit or the message silently loses its reply link.
	EditMessage(chatID, messageID, text, replyTo, format string) error
}

// APIError represents a messenger API error with enough detail for retry decisions.
type APIError struct {
	Platform    string // "tg", "max", "vk"
	Code        int    // HTTP status or API error code
	Description string
	RetryAfter  int // seconds to wait before retry, 0 if not specified
}

func (e *APIError) Error() string {
	return e.Platform + " API: " + e.Description
}

// IsRetryable returns true for rate limits and server errors.
func (e *APIError) IsRetryable() bool {
	if e.RetryAfter > 0 {
		return true
	}
	if e.Platform == "vk" { // its codes are not HTTP statuses: both of these ask to come back later
		return e.Code == 1 || e.Code == 10
	}
	// 429 = rate limit, 5xx = server errors
	return e.Code == 429 || e.Code >= 500
}

// Updates is a list of them as a messenger answers it. What one of them holds in an unexpected form is left
// empty: after an error the messenger would return the same list, and nothing would come after it.
type Updates[U any] []U

func (l *Updates[U]) UnmarshalJSON(data []byte) error {
	var list []json.RawMessage
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	*l = make([]U, len(list))
	for i, update := range list {
		if err := json.Unmarshal(update, &(*l)[i]); err != nil {
			log.Printf("update read in part: %v", err)
		}
	}
	return nil
}
