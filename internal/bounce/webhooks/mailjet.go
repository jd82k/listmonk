package webhooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
)

// mailjetEvent is a Mailjet event notification
// (https://dev.mailjet.com/docs/email-api/webhooks/event-types.md).
type mailjetEvent struct {
	Event      string `json:"event"`
	Time       int64  `json:"time"`
	Email      string `json:"email"`
	HardBounce bool   `json:"hard_bounce"`

	// Payload is the message's X-MJ-EventPayload header: its models.MessageRef.
	Payload string `json:"Payload"`
}

// Mailjet handles bounce, complaint and unsubscribe webhook notifications from
// Mailjet.
// Mailjet does not sign them: it sends the basic auth credentials written in
// the webhook URL (https://user:password@host/...).
type Mailjet struct {
	authHandler echo.HandlerFunc
}

// NewMailjet returns a new Mailjet webhook handler for the basic auth credentials.
func NewMailjet(username, password string) *Mailjet {
	return &Mailjet{
		authHandler: middleware.BasicAuth(makePostmarkAuthHandler(username, password))(func(c *echo.Context) error {
			return nil
		}),
	}
}

// ProcessBounce checks a Mailjet notification's credentials and returns its
// bounces, and those who unsubscribed. The body is one event, or an array of
// them when Mailjet groups events.
//
// Mailjet puts its own List-Unsubscribe header in every message, in place of
// listmonk's, and cannot be told not to: a recipient who unsubscribes with their
// mail program's button unsubscribes at Mailjet, which sends an unsub event.
func (m *Mailjet) ProcessBounce(body []byte, c *echo.Context) ([]models.Bounce, []models.ProviderUnsubscribe, error) {
	if err := m.authHandler(c); err != nil {
		return nil, nil, err
	}

	var raws []json.RawMessage
	if b := bytes.TrimSpace(body); len(b) > 0 && b[0] == '[' {
		if err := json.Unmarshal(b, &raws); err != nil {
			return nil, nil, fmt.Errorf("error unmarshalling Mailjet notification: %v", err)
		}
	} else {
		raws = []json.RawMessage{b}
	}

	var (
		out    []models.Bounce
		unsubs []models.ProviderUnsubscribe
	)
	for _, raw := range raws {
		var e mailjetEvent
		if err := json.Unmarshal(raw, &e); err != nil {
			return nil, nil, fmt.Errorf("error unmarshalling Mailjet notification: %v", err)
		}

		// Nothing to record without an e-mail, and a retry would not change
		// that: Mailjet's "Send test" in its event settings sends such events.
		// Refusing it would have Mailjet retry every 30 seconds for a day.
		email := strings.ToLower(strings.TrimSpace(e.Email))
		if email == "" {
			continue
		}

		var typ string
		switch e.Event {
		case "bounce":
			typ = models.BounceTypeSoft
			if e.HardBounce {
				typ = models.BounceTypeHard
			}
		case "spam":
			typ = models.BounceTypeComplaint
		case "unsub":
			u := models.ProviderUnsubscribe{Email: email}
			_ = json.Unmarshal([]byte(e.Payload), &u.MessageRef)
			unsubs = append(unsubs, u)
			continue
		default:
			// Ignore other events (sent, open, click, blocked). A
			// blocked message is one that Mailjet did not send, often to an
			// address that bounced before: that bounce was recorded then, and
			// it may have been only temporary (a full mailbox).
			continue
		}

		t := time.Now()
		if e.Time > 0 {
			t = time.Unix(e.Time, 0)
		}

		out = append(out, models.Bounce{
			Email:     email,
			Type:      typ,
			Source:    "mailjet",
			Meta:      raw,
			CreatedAt: t,
		})
	}

	return out, unsubs, nil
}
