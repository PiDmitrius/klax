package max

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PiDmitrius/klax/internal/timing"
	"github.com/PiDmitrius/klax/internal/transport"
)

type pollTransport func(*http.Request) (*http.Response, error)

func (f pollTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPollBudget(t *testing.T) {
	b := New("test-token")
	budgets := []time.Duration{30 * time.Second, 10 * time.Second, 10 * time.Second}
	calls := 0
	b.client.Transport = pollTransport(func(r *http.Request) (*http.Response, error) {
		deadline, ok := r.Context().Deadline()
		if !ok || time.Until(deadline) < budgets[calls]-time.Second || time.Until(deadline) > budgets[calls] {
			t.Fatalf("call %d has an unexpected deadline: %v", calls, deadline)
		}
		if r.Header.Get("Authorization") != "test-token" {
			t.Fatal("missing authorization")
		}
		body := `{"user_id":1}`
		if r.URL.Path == "/updates" {
			want := "29"
			if calls == 1 {
				want = "0"
			}
			if r.URL.Query().Get("timeout") != want {
				t.Fatalf("call %d query = %s", calls, r.URL.RawQuery)
			}
			body = `{"updates":[],"marker":1}`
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

// MAX tells where its updates go on, and a bot goes on from there.
func TestGetUpdatesKeepsThePosition(t *testing.T) {
	b := New("test-token")
	for _, step := range []struct {
		name     string
		hold     time.Duration
		asked    string // from
		status   int
		answer   string
		updates  int
		position string
	}{
		{"the last update of a bot new to klax", 0, "", 200, `{"updates":[{}],"marker":5}`, 0, "5"},
		{"what came meanwhile", 0, "5", 200, `{"updates":[{},{}],"marker":7}`, 2, "7"},
		{"nothing new", timing.PollHold, "7", 200, `{"updates":[],"marker":null}`, 0, "7"},
		{"out of order", timing.PollHold, "7", 502, ``, 0, "7"},
		{"the position refused", timing.PollHold, "7", 400, ``, 0, ""},
		{"a new message", timing.PollHold, "", 200, `{"updates":[{}],"marker":9}`, 1, "9"},
	} {
		b.client.Transport = pollTransport(func(r *http.Request) (*http.Response, error) {
			if got := r.URL.Query().Get("marker"); got != step.asked || r.URL.Query().Has("marker") != (step.asked != "") {
				t.Errorf("%s: asked from %q, want %q", step.name, got, step.asked)
			}
			return &http.Response{StatusCode: step.status, Body: io.NopCloser(strings.NewReader(step.answer))}, nil
		})
		updates, err := b.GetUpdates(step.hold)
		if len(updates) != step.updates || b.Position != step.position || (err == nil) != (step.status == 200) {
			t.Errorf("%s: %d updates, position %q, error %v; want %d, %q", step.name, len(updates), b.Position, err, step.updates, step.position)
		}
	}
}

// What a file server answers with an error is not the file.
func TestDownloadURLReportsARefusal(t *testing.T) {
	b := New("test-token")
	b.client.Transport = pollTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusBadGateway, Status: "502 Bad Gateway", Body: io.NopCloser(strings.NewReader("oops"))}, nil
	})
	if data, err := b.DownloadURL("https://files.test/a"); err == nil || !strings.Contains(err.Error(), "502 Bad Gateway") {
		t.Fatalf("file %q, error %v", data, err)
	}
}

// MAX refuses an edit with the status of a success.
func TestEditMessageReportsARefusal(t *testing.T) {
	b := New("test-token")
	for answer, refused := range map[string]bool{
		`{"success":true}`: false,
		`{"success":false,"code":"not.found","message":"Resource not found"}`:   true,
		`{"success":"false","code":"not.found","message":"Resource not found"}`: true,
	} {
		b.client.Transport = pollTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(answer))}, nil
		})
		var apiErr *transport.APIError
		err := b.EditMessage("5", "m1", "text", "", "")
		if (err != nil) != refused || refused && (!errors.As(err, &apiErr) || apiErr.IsRetryable() || !strings.Contains(err.Error(), "not.found")) {
			t.Errorf("%s: %v", answer, err)
		}
	}
}
