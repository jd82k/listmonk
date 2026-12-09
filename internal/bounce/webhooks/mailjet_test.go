package webhooks

import (
	"bytes"
	"net/http/httptest"
	"testing"

	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

// mailjetPost processes body as a Mailjet notification sent with the basic auth credentials user, pass.
func mailjetPost(m *Mailjet, user, pass, body string) ([]models.Bounce, error) {
	req := httptest.NewRequest("POST", "/webhooks/channel/x", bytes.NewBufferString(body))
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	return m.ProcessBounce([]byte(body), echo.New().NewContext(req, httptest.NewRecorder()))
}

func TestMailjet(t *testing.T) {
	m := NewMailjet("mj", "secret")

	// One event per request, as in Mailjet's samples.
	hard := `{"event":"bounce","time":1430812195,"MessageID":13792286917004336,"email":" Jo@Example.com ","blocked":false,"hard_bounce":true,"error_related_to":"recipient","error":"user unknown"}`
	bs, err := mailjetPost(m, "mj", "secret", hard)
	if err != nil || len(bs) != 1 || bs[0].Email != "jo@example.com" || bs[0].Type != models.BounceTypeHard || bs[0].Source != "mailjet" ||
		bs[0].CreatedAt.Unix() != 1430812195 || string(bs[0].Meta) != hard {
		t.Fatalf("hard bounce: %v %+v", err, bs)
	}

	soft := `{"event":"bounce","time":1430812195,"email":"a@example.com","hard_bounce":false,"error_related_to":"recipient","error":"quota exceeded"}`
	if bs, err := mailjetPost(m, "mj", "secret", soft); err != nil || len(bs) != 1 || bs[0].Type != models.BounceTypeSoft {
		t.Fatalf("soft bounce: %v %+v", err, bs)
	}

	spam := `{"event":"spam","time":1430812195,"email":"a@example.com","source":"JMRPP"}`
	if bs, err := mailjetPost(m, "mj", "secret", spam); err != nil || len(bs) != 1 || bs[0].Type != models.BounceTypeComplaint {
		t.Fatalf("spam: %v %+v", err, bs)
	}

	// Blocked messages were not sent: they are not bounces.
	blocked := `{"event":"blocked","email":"a@example.com","error_related_to":"mailjet","error":"preblocked"}`
	if bs, err := mailjetPost(m, "mj", "secret", blocked); err != nil || len(bs) != 0 {
		t.Fatalf("blocked: %v %+v", err, bs)
	}

	// An event with no email, as Mailjet's "Send test" sends: nothing to record,
	// and no error, or Mailjet retries it for a day.
	for _, b := range []string{`{"event":"bounce","email":"","time":0}`, `{"event":"spam"}`} {
		if bs, err := mailjetPost(m, "mj", "secret", b); err != nil || len(bs) != 0 {
			t.Fatalf("no email %s: %v %+v", b, err, bs)
		}
	}

	// Grouped events: an array, with the events that are not bounces left out.
	group := `[` + hard + `,{"event":"open","email":"b@example.com"},` + spam + `]`
	if bs, err := mailjetPost(m, "mj", "secret", group); err != nil || len(bs) != 2 || bs[0].Type != models.BounceTypeHard ||
		bs[1].Type != models.BounceTypeComplaint || string(bs[0].Meta) != hard {
		t.Fatalf("grouped: %v %+v", err, bs)
	}
	if bs, err := mailjetPost(m, "mj", "secret", `{"event":"sent","email":"a@example.com"}`); err != nil || len(bs) != 0 {
		t.Fatalf("sent: %v %+v", err, bs)
	}

	// Refused: no credentials, wrong ones, and a body that is not JSON.
	if _, err := mailjetPost(m, "", "", hard); echo.StatusCode(err) != 401 {
		t.Fatalf("no credentials: %v", err)
	}
	if _, err := mailjetPost(m, "mj", "wrong", hard); echo.StatusCode(err) != 401 {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := mailjetPost(m, "mj", "secret", `{"event":`); err == nil {
		t.Fatal("accepted malformed JSON")
	}

	// Without configured credentials, nothing is accepted.
	if _, err := mailjetPost(NewMailjet("", ""), "", "", hard); err == nil {
		t.Fatal("accepted a notification without configured credentials")
	}
}
