package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/knadh/listmonk/models"
)

// resendNotif is a Resend webhook event (https://resend.com/docs/dashboard/webhooks/event-types).
type resendNotif struct {
	Type      string `json:"type"`
	CreatedAt string `json:"created_at"`
	Data      struct {
		EmailID string          `json:"email_id"`
		To      json.RawMessage `json:"to"`
		Bounce  struct {
			Type    string `json:"type"`
			SubType string `json:"subType"`
			Message string `json:"message"`
		} `json:"bounce"`
	} `json:"data"`
}

// Resend handles bounce and complaint webhook notifications from Resend.
type Resend struct {
	key []byte
}

// NewResend returns a new Resend webhook handler for the endpoint's signing secret, as Resend shows
// it: "whsec_" followed by the base64 key.
func NewResend(secret string) (*Resend, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(strings.TrimSpace(secret), "whsec_"))
	if err != nil {
		return nil, fmt.Errorf("invalid Resend signing secret: %v", err)
	}

	// An empty or very short key would let anyone sign a notification.
	if len(key) < 16 {
		return nil, fmt.Errorf("invalid Resend signing secret: too short")
	}

	return &Resend{key: key}, nil
}

// ProcessBounce verifies a Resend webhook notification and returns its bounces. Resend signs as Svix
// does: HMAC-SHA256 of "{svix-id}.{svix-timestamp}.{body}", base64 encoded, in the space separated
// "v1,{signature}" list of the svix-signature header.
func (r *Resend) ProcessBounce(id, timestamp, signature string, body []byte) ([]models.Bounce, error) {
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid signature timestamp")
	}

	// Verify timestamp tolerance (300 seconds), so that a notification cannot be replayed later.
	if math.Abs(float64(time.Now().Unix()-ts)) > 300 {
		return nil, fmt.Errorf("signature timestamp expired")
	}

	mac := hmac.New(sha256.New, r.key)
	mac.Write([]byte(id + "." + timestamp + "." + string(body)))
	expected := mac.Sum(nil)

	valid := false
	for _, part := range strings.Fields(signature) {
		ver, sig, ok := strings.Cut(part, ",")
		if !ok || ver != "v1" {
			continue
		}

		sigB, err := base64.StdEncoding.DecodeString(sig)
		if err == nil && hmac.Equal(sigB, expected) {
			valid = true
			break
		}
	}
	if !valid {
		return nil, fmt.Errorf("invalid signature")
	}

	var n resendNotif
	if err := json.Unmarshal(body, &n); err != nil {
		return nil, fmt.Errorf("error unmarshalling Resend notification: %v", err)
	}

	// Map event to bounce type.
	var typ string
	switch n.Type {
	case "email.bounced":
		// "Permanent" is a hard bounce, as is an address on Resend's suppression list. "Transient"
		// and "Undetermined" are soft.
		typ = models.BounceTypeSoft
		if n.Data.Bounce.Type == "Permanent" {
			typ = models.BounceTypeHard
		}
	case "email.complained":
		typ = models.BounceTypeComplaint
	default:
		// Ignore other events (sent, delivered, opened etc.).
		return nil, nil
	}

	t, _ := time.Parse(time.RFC3339, n.CreatedAt)
	if t.IsZero() {
		t = time.Now()
	}

	var out []models.Bounce
	for _, to := range resendRecipients(n.Data.To) {
		out = append(out, models.Bounce{
			Email:     to,
			Type:      typ,
			Source:    "resend",
			Meta:      json.RawMessage(body),
			CreatedAt: t,
		})
	}

	return out, nil
}

// resendRecipients returns the e-mail addresses in a notification's "to", which is a list of
// addresses or a single one, each either "a@b.c" or "Name <a@b.c>".
func resendRecipients(raw json.RawMessage) []string {
	var to []string
	if err := json.Unmarshal(raw, &to); err != nil {
		var one string
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil
		}
		to = []string{one}
	}

	var out []string
	for _, t := range to {
		if a, err := mail.ParseAddress(t); err == nil {
			out = append(out, strings.ToLower(a.Address))
		}
	}

	return out
}
