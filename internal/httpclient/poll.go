package httpclient

import (
	"net/http"
	"time"

	"github.com/PiDmitrius/klax/internal/timing"
)

// Poll gives a request the platform may hold open the time for it.
func Poll(client *http.Client, hold time.Duration) *http.Client {
	c := *client
	if hold > 0 {
		c.Timeout = timing.PollTimeout
	}
	return &c
}
