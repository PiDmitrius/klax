package transport

import "testing"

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
