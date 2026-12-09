package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/knadh/listmonk/models"
)

// mailgunNotif is a Mailgun webhook notification
// (https://documentation.mailgun.com/docs/mailgun/user-manual/webhooks/securing-webhooks).
type mailgunNotif struct {
	Signature struct {
		Timestamp string `json:"timestamp"`
		Token     string `json:"token"`
		Signature string `json:"signature"`
	} `json:"signature"`
	EventData json.RawMessage `json:"event-data"`
}

// mailgunEvent is the "event-data" of a Mailgun webhook notification
// (https://documentation.mailgun.com/docs/mailgun/user-manual/webhooks/webhook-payloads).
type mailgunEvent struct {
	Event     string  `json:"event"`
	Severity  string  `json:"severity"`
	Recipient string  `json:"recipient"`
	Timestamp float64 `json:"timestamp"`
}

// mailgunNow returns the current time. Tests may replace it.
var mailgunNow = time.Now

// Mailgun handles bounce and complaint webhook notifications from Mailgun.
type Mailgun struct {
	key []byte
}

// NewMailgun returns a new Mailgun webhook handler for the account's HTTP webhook signing key.
func NewMailgun(signingKey string) (*Mailgun, error) {
	key := strings.TrimSpace(signingKey)

	// An empty key would let anyone sign a notification.
	if key == "" {
		return nil, fmt.Errorf("invalid Mailgun signing key: empty")
	}

	return &Mailgun{key: []byte(key)}, nil
}

// ProcessBounce verifies a Mailgun webhook notification and returns its bounces. Mailgun signs with
// HMAC-SHA256 of "{timestamp}{token}", hex encoded, in the notification's "signature" object.
func (m *Mailgun) ProcessBounce(body []byte) ([]models.Bounce, error) {
	var n mailgunNotif
	if err := json.Unmarshal(body, &n); err != nil {
		return nil, fmt.Errorf("error unmarshalling Mailgun notification: %v", err)
	}

	ts, err := strconv.ParseInt(n.Signature.Timestamp, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid signature timestamp")
	}

	// Verify timestamp tolerance (300 seconds), so that a notification cannot be replayed later.
	if math.Abs(float64(mailgunNow().Unix()-ts)) > 300 {
		return nil, fmt.Errorf("signature timestamp expired")
	}

	mac := hmac.New(sha256.New, m.key)
	mac.Write([]byte(n.Signature.Timestamp + n.Signature.Token))
	expected := mac.Sum(nil)

	sigB, err := hex.DecodeString(n.Signature.Signature)
	if err != nil || !hmac.Equal(sigB, expected) {
		return nil, fmt.Errorf("invalid signature")
	}

	var e mailgunEvent
	if err := json.Unmarshal(n.EventData, &e); err != nil {
		return nil, fmt.Errorf("error unmarshalling Mailgun notification: %v", err)
	}

	// Map event to bounce type.
	var typ string
	switch e.Event {
	case "failed":
		// "permanent" is a hard bounce, "temporary" is soft.
		switch e.Severity {
		case "permanent":
			typ = models.BounceTypeHard
		case "temporary":
			typ = models.BounceTypeSoft
		default:
			return nil, nil
		}
	case "complained":
		typ = models.BounceTypeComplaint
	default:
		// Ignore other events (accepted, delivered, opened etc.).
		return nil, nil
	}

	email := strings.ToLower(strings.TrimSpace(e.Recipient))
	if email == "" {
		return nil, fmt.Errorf("no recipient in Mailgun notification")
	}

	t := mailgunNow()
	if e.Timestamp > 0 {
		sec, frac := math.Modf(e.Timestamp)
		t = time.Unix(int64(sec), int64(frac*1e9))
	}

	return []models.Bounce{{
		Email:     email,
		Type:      typ,
		Source:    "mailgun",
		Meta:      n.EventData,
		CreatedAt: t,
	}}, nil
}
