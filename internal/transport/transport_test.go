package transport

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestIsRetryable(t *testing.T) {
	for _, tc := range []struct {
		err  APIError
		want bool
	}{
		{APIError{Platform: "tg", Code: 400}, false},
		{APIError{Platform: "tg", Code: 429}, true},
		{APIError{Platform: "max", Code: 502}, true},
		{APIError{Platform: "vk", Code: 6, RetryAfter: 1}, true},
		{APIError{Platform: "vk", Code: 10}, true},
		{APIError{Platform: "vk", Code: 901}, false}, // the user has not allowed messages
		{APIError{Platform: "vk", Code: 909}, false}, // too old to be edited
	} {
		if got := tc.err.IsRetryable(); got != tc.want {
			t.Errorf("%+v: retryable = %v, want %v", tc.err, got, tc.want)
		}
	}
}

// An update klax cannot read takes nothing with it; an answer that is no list is an error.
func TestUpdatesAreReadOneByOne(t *testing.T) {
	type update struct {
		ID   int
		Text string
		From struct{ ID int }
	}
	var got Updates[update]
	if err := json.Unmarshal([]byte(`[{"id":1,"text":"a"},{"id":2,"text":{"new":"form"},"from":{"id":5}},7,{"id":3,"text":"c"}]`), &got); err != nil {
		t.Fatal(err)
	}
	want := Updates[update]{{ID: 1, Text: "a"}, {ID: 2}, {}, {ID: 3, Text: "c"}}
	want[1].From.ID = 5
	if !slices.Equal(got, want) {
		t.Fatalf("read %+v, want %+v", got, want)
	}
	if err := json.Unmarshal([]byte(`{"id":1}`), &got); err == nil {
		t.Fatal("an object is read as a list")
	}
}
