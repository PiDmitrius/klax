package vk

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PiDmitrius/klax/internal/timing"
)

type pollTransport func(*http.Request) (*http.Response, error)

func (f pollTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPollBudget(t *testing.T) {
	b := New("test-token")
	b.lpServer, b.lpKey, b.Position = "https://poll.example/", "key", "1"
	budgets := []time.Duration{30 * time.Second, 10 * time.Second, 10 * time.Second}
	calls := 0
	b.client.Transport = pollTransport(func(r *http.Request) (*http.Response, error) {
		deadline, ok := r.Context().Deadline()
		if !ok || time.Until(deadline) < budgets[calls]-time.Second || time.Until(deadline) > budgets[calls] {
			t.Fatalf("call %d has an unexpected deadline: %v", calls, deadline)
		}
		body := `{"response":{"groups":[{"id":1}]}}`
		if calls < 2 {
			if want := []string{"29", "0"}[calls]; r.URL.Query().Get("wait") != want {
				t.Fatalf("call %d query = %s", calls, r.URL.RawQuery)
			}
			body = `{"ts":"2","updates":[]}`
		}
		calls++
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	if _, err := b.GetUpdates(timing.PollHold); err != nil {
		t.Fatal(err)
	}
	if _, err := b.GetUpdates(0); err != nil {
		t.Fatal(err)
	}
	if _, err := b.GetMe(); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
}

// A new key goes on from the last update taken. Only VK can say that the updates after it are gone.
func TestGetUpdatesKeepsThePosition(t *testing.T) {
	b := New("test-token")
	b.Position = "3"
	keys := 0
	for _, step := range []struct {
		name, asked string // with the key and from the update
		answer      string
		updates     int
		position    string
	}{
		{"after a restart", "k1 3", `{"ts":"4","updates":[{}]}`, 1, "4"},
		{"the key has expired", "k1 4", `{"failed":2}`, 0, "4"},
		{"a new key", "k2 4", `{"ts":"6","updates":[{},{}]}`, 2, "6"},
		{"the updates are gone", "k2 6", `{"failed":1,"ts":50}`, 0, "50"},
		{"everything is lost", "k2 50", `{"failed":3}`, 0, "90"},
		{"from now on", "k3 90", `{"ts":"90","updates":[]}`, 0, "90"},
	} {
		b.client.Transport = pollTransport(func(r *http.Request) (*http.Response, error) {
			answer := step.answer
			if r.URL.Host != "poll.example" {
				keys++
				answer = fmt.Sprintf(`{"response":{"server":"https://poll.example/","key":"k%d","ts":"90"}}`, keys)
			} else if got := r.URL.Query().Get("key") + " " + r.URL.Query().Get("ts"); got != step.asked {
				t.Errorf("%s: asked with %s, want %s", step.name, got, step.asked)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(answer))}, nil
		})
		updates, err := b.GetUpdates(0)
		if err != nil || len(updates) != step.updates || b.Position != step.position {
			t.Errorf("%s: %d updates, position %q, error %v; want %d, %q", step.name, len(updates), b.Position, err, step.updates, step.position)
		}
	}
}
