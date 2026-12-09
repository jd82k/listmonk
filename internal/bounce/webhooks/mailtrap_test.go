package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/knadh/listmonk/models"
)

const mailtrapTestSecret = "0123456789abcdef0123456789abcdef"

// mailtrapSign returns the Mailtrap-Signature of body signed with secret.
func mailtrapSign(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}

func TestMailtrap(t *testing.T) {
	m, err := NewMailtrap(" " + mailtrapTestSecret + "\n")
	if err != nil {
		t.Fatal(err)
	}

	hard := `{"event":"bounce","timestamp":1728669700,"sending_stream":"bulk","message_id":"1df37d17-0286-4d8b-8edf-bc4ec5be86e6","email":" Jo@Example.com ","event_id":"bede7236-2284-43d6-a953-1fdcafd0fdbc","response":"550 5.1.1 User unknown","response_code":550,"bounce_category":"invalid recipient","sending_domain_name":"example.com"}`
	soft := `{"event":"soft bounce","timestamp":1728669700,"email":"a@example.com","response":"4.7.1 Temporary error, please retry","response_code":451,"bounce_category":"greylisting"}`
	spam := `{"event":"spam","timestamp":1728669700,"email":"b@example.com"}`
	reject := `{"event":"reject","timestamp":1728669700,"email":"c@example.com","reason":"Recipient in suppression list. Reason: unsubscription"}`
	delivery := `{"event":"delivery","timestamp":1728669700,"email":"d@example.com"}`
	unsub := `{"event":"unsubscribe","timestamp":1728669700,"sending_stream":"bulk","message_id":"1df37d17-0286-4d8b-8edf-bc4ec5be86e6","email":" E@Example.com ","event_id":"0d3b8a64-3c4b-4a8e-9e43-7d1c0a5b2f11","sending_domain_name":"example.com","ip":"127.0.0.1","user_agent":"Mozilla/5.0",` +
		`"custom_variables":{"campaign":"6d4da0cc-5712-4de1-9d48-5388606e5705"}}`

	// JSON: one envelope with the events.
	body := `{"events":[` + hard + `,` + soft + `,` + spam + `,` + reject + `,` + delivery + `,` + unsub + `]}`
	bs, us, err := m.ProcessBounce(mailtrapSign(mailtrapTestSecret, body), []byte(body))
	if err != nil || len(bs) != 3 || len(us) != 1 || us[0].Email != "e@example.com" ||
		us[0].CampaignUUID != "6d4da0cc-5712-4de1-9d48-5388606e5705" {
		t.Fatalf("JSON: %v %+v %v", err, bs, us)
	}
	if bs[0].Email != "jo@example.com" || bs[0].Type != models.BounceTypeHard || bs[0].Source != "mailtrap" ||
		bs[0].CreatedAt.Unix() != 1728669700 || string(bs[0].Meta) != hard {
		t.Fatalf("bounce: %+v", bs[0])
	}
	if bs[1].Type != models.BounceTypeSoft || bs[2].Type != models.BounceTypeComplaint || bs[2].Email != "b@example.com" {
		t.Fatalf("soft bounce, spam: %+v", bs)
	}

	// JSON Lines: one event per line.
	lines := hard + "\n" + reject + "\n" + spam + "\n"
	if bs, _, err := m.ProcessBounce(mailtrapSign(mailtrapTestSecret, lines), []byte(lines)); err != nil || len(bs) != 2 ||
		bs[0].Type != models.BounceTypeHard || bs[1].Type != models.BounceTypeComplaint {
		t.Fatalf("JSON Lines: %v %+v", err, bs)
	}

	// An event with no email: nothing to record, and no error.
	noEmail := `{"events":[{"event":"bounce","email":""},{"event":"unsubscribe"}]}`
	if bs, us, err := m.ProcessBounce(mailtrapSign(mailtrapTestSecret, noEmail), []byte(noEmail)); err != nil || len(bs) != 0 || len(us) != 0 {
		t.Fatalf("no email: %v %+v %v", err, bs, us)
	}

	// Refused: no signature, a changed body, someone else's secret, and a body that is not JSON.

	if _, _, err := m.ProcessBounce("", []byte(body)); err == nil {
		t.Fatal("accepted no signature")
	}
	changed := `{"events":[` + spam + `]}`
	if _, _, err := m.ProcessBounce(mailtrapSign(mailtrapTestSecret, body), []byte(changed)); err == nil {
		t.Fatal("accepted a changed body")
	}
	if _, _, err := m.ProcessBounce(mailtrapSign("fedcba9876543210fedcba9876543210", body), []byte(body)); err == nil {
		t.Fatal("accepted another secret's signature")
	}
	bad := `{"events":[`
	if _, _, err := m.ProcessBounce(mailtrapSign(mailtrapTestSecret, bad), []byte(bad)); err == nil {
		t.Fatal("accepted malformed JSON")
	}

	if _, err := NewMailtrap("  "); err == nil {
		t.Fatal("accepted an empty secret")
	}
}
