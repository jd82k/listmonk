package webhooks

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/knadh/listmonk/models"
)

// mailtrapEvent is a Mailtrap webhook event
// (https://docs.mailtrap.io/email-api-smtp/advanced/webhooks).
type mailtrapEvent struct {
	Event     string `json:"event"`
	Timestamp int64  `json:"timestamp"`
	Email     string `json:"email"`

	// CustomVariables are the message's X-MT-Custom-Variables header: its
	// models.MessageRef.
	CustomVariables json.RawMessage `json:"custom_variables"`
}

// Mailtrap handles bounce, complaint and unsubscribe webhook notifications from
// Mailtrap.
type Mailtrap struct {
	key []byte
}

// NewMailtrap returns a new Mailtrap webhook handler for the webhook's signing secret.
func NewMailtrap(signingSecret string) (*Mailtrap, error) {
	key := strings.TrimSpace(signingSecret)

	// An empty key would let anyone sign a notification.
	if key == "" {
		return nil, fmt.Errorf("invalid Mailtrap signing secret: empty")
	}

	return &Mailtrap{key: []byte(key)}, nil
}

// ProcessBounce verifies a Mailtrap webhook notification and returns its bounces,
// and those who unsubscribed.
//
// Mailtrap puts its own List-Unsubscribe header in messages of its bulk stream:
// a recipient who unsubscribes with their mail program's button unsubscribes at
// Mailtrap, from all mail of the sending domain, and Mailtrap sends an
// unsubscribe event and rejects later messages to them.
//
// Mailtrap signs the raw body with HMAC-SHA256, hex encoded, in the header
// Mailtrap-Signature. The body is JSON ({"events": [...]}) or JSON Lines (one
// event per line), as chosen in the webhook's settings.
func (m *Mailtrap) ProcessBounce(sig string, body []byte) ([]models.Bounce, []models.ProviderUnsubscribe, error) {
	sigB, err := hex.DecodeString(strings.TrimSpace(sig))
	if err != nil || len(sigB) == 0 {
		return nil, nil, fmt.Errorf("invalid signature")
	}
	mac := hmac.New(sha256.New, m.key)
	mac.Write(body)
	if !hmac.Equal(sigB, mac.Sum(nil)) {
		return nil, nil, fmt.Errorf("invalid signature")
	}

	// Read the events of both formats: each top-level object is either the
	// JSON envelope with its events, or one JSON Lines event.
	var raws []json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(body))
	for {
		var obj struct {
			Events []json.RawMessage `json:"events"`
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, nil, fmt.Errorf("error unmarshalling Mailtrap notification: %v", err)
		}
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, nil, fmt.Errorf("error unmarshalling Mailtrap notification: %v", err)
		}
		if obj.Events != nil {
			raws = append(raws, obj.Events...)
		} else {
			raws = append(raws, raw)
		}
	}

	var (
		out    []models.Bounce
		unsubs []models.ProviderUnsubscribe
	)
	for _, raw := range raws {
		var e mailtrapEvent
		if err := json.Unmarshal(raw, &e); err != nil {
			return nil, nil, fmt.Errorf("error unmarshalling Mailtrap notification: %v", err)
		}

		email := strings.ToLower(strings.TrimSpace(e.Email))
		if email == "" {
			// Nothing to record, and a retry would not change that.
			continue
		}

		var typ string
		switch e.Event {
		case "bounce":
			typ = models.BounceTypeHard
		case "soft bounce":
			typ = models.BounceTypeSoft
		case "spam":
			typ = models.BounceTypeComplaint
		case "unsubscribe":
			u := models.ProviderUnsubscribe{Email: email}
			_ = json.Unmarshal(e.CustomVariables, &u.MessageRef)
			unsubs = append(unsubs, u)
			continue
		default:
			// Ignore other events. A "reject" is a message to an address already
			// on Mailtrap's suppression list, after a bounce, complaint or
			// unsubscription that was recorded then.
			continue
		}

		t := time.Now()
		if e.Timestamp > 0 {
			t = time.Unix(e.Timestamp, 0)
		}

		out = append(out, models.Bounce{
			Email:     email,
			Type:      typ,
			Source:    "mailtrap",
			Meta:      raw,
			CreatedAt: t,
		})
	}

	return out, unsubs, nil
}
