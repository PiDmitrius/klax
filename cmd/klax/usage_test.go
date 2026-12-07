package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestFormatCodexUsage(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	cases := []struct {
		name, body, want string
	}{
		{
			name: "weekly limit as primary",
			body: `{"rate_limit":{"primary_window":{"used_percent":2,"limit_window_seconds":604800,"reset_at":1800090000,"reset_after_seconds":90000},"secondary_window":null}}`,
			want: "📊 Usage (Codex)\n📅 7д: <b>2%</b> (сброс через <b>1д1ч</b>)",
		},
		{
			name: "five hours and week",
			body: `{"rate_limit":{"primary_window":{"used_percent":41.7,"limit_window_seconds":18000,"reset_at":1800003660},"secondary_window":{"used_percent":12,"limit_window_seconds":604800,"reset_at":1800172800}}}`,
			want: "📊 Usage (Codex)\n⏱ 5ч: <b>41%</b> (сброс через <b>1ч1м</b>)\n📅 7д: <b>12%</b> (сброс через <b>2д</b>)",
		},
		{
			name: "missing reset_at and other window",
			body: `{"rate_limit":{"primary_window":{"used_percent":5,"limit_window_seconds":86400}}}`,
			want: "📊 Usage (Codex)\n⏱ 1д: <b>5%</b>",
		},
		{
			name: "no rate limit",
			body: `{"rate_limit":null}`,
			want: "📊 Usage (Codex)\nЛимиты: —",
		},
		{
			name: "additional limits",
			body: `{"rate_limit":{"primary_window":{"used_percent":1,"limit_window_seconds":18000}},"additional_rate_limits":[{"limit_name":"","metered_feature":"a<b","rate_limit":{"primary_window":{"used_percent":3,"limit_window_seconds":604800}}},{"limit_name":"empty","rate_limit":null}]}`,
			want: "📊 Usage (Codex)\n⏱ 5ч: <b>1%</b>\n\na&lt;b\n📅 7д: <b>3%</b>",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var u codexUsageResp
			if err := json.Unmarshal([]byte(c.body), &u); err != nil {
				t.Fatal(err)
			}
			if got := formatCodexUsage(&u, now); got != c.want {
				t.Fatalf("got\n%q\nwant\n%q", got, c.want)
			}
		})
	}
}
