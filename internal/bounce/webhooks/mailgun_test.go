package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"testing"
	"time"

	"github.com/knadh/listmonk/models"
)

const mailgunTestKey = "test-mailgun-signing-key"

// mailgunBody returns a notification with the given event-data, signed with key at ts.
func mailgunBody(key string, ts time.Time, eventData string) []byte {
	stamp := strconv.FormatInt(ts.Unix(), 10)
	token := "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6ab"
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(stamp + token))
	sig := hex.EncodeToString(mac.Sum(nil))

	return []byte(`{"signature":{"timestamp":"` + stamp + `","token":"` + token + `","signature":"` + sig + `"},"event-data":` + eventData + `}`)
}

func TestMailgun(t *testing.T) {
	m, err := NewMailgun("  " + mailgunTestKey + "\n")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()

	permanent := `{"event":"failed","severity":"permanent","recipient":" Jo@Example.com ","timestamp":1770918175.5923693}`
	bs, err := m.ProcessBounce(mailgunBody(mailgunTestKey, now, permanent))
	if err != nil || len(bs) != 1 || bs[0].Email != "jo@example.com" || bs[0].Type != models.BounceTypeHard || bs[0].Source != "mailgun" ||
		bs[0].CreatedAt.Unix() != 1770918175 || string(bs[0].Meta) != permanent {
		t.Fatalf("permanent failure: %v %+v", err, bs)
	}

	temporary := `{"event":"failed","severity":"temporary","recipient":"a@example.com"}`
	if bs, err := m.ProcessBounce(mailgunBody(mailgunTestKey, now, temporary)); err != nil || len(bs) != 1 || bs[0].Type != models.BounceTypeSoft || bs[0].CreatedAt.IsZero() {
		t.Fatalf("temporary failure: %v %+v", err, bs)
	}

	complained := `{"event":"complained","recipient":"a@example.com","timestamp":1770920772.2684145}`
	if bs, err := m.ProcessBounce(mailgunBody(mailgunTestKey, now, complained)); err != nil || len(bs) != 1 || bs[0].Type != models.BounceTypeComplaint {
		t.Fatalf("complaint: %v %+v", err, bs)
	}

	delivered := `{"event":"delivered","recipient":"a@example.com"}`
	if bs, err := m.ProcessBounce(mailgunBody(mailgunTestKey, now, delivered)); err != nil || len(bs) != 0 {
		t.Fatalf("delivered: %v %+v", err, bs)
	}

	// Refused: a changed signature, someone else's key, notifications signed too long ago or in the
	// future, and a body that is not JSON.
	tampered := mailgunBody(mailgunTestKey, now, permanent)
	i := len(`{"signature":{"timestamp":"` + strconv.FormatInt(now.Unix(), 10) + `","token":"a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6ab","signature":"`)
	if tampered[i] == '0' {
		tampered[i] = '1'
	} else {
		tampered[i] = '0'
	}
	if _, err := m.ProcessBounce(tampered); err == nil {
		t.Fatal("accepted a changed signature")
	}
	if _, err := m.ProcessBounce(mailgunBody("another key", now, permanent)); err == nil {
		t.Fatal("accepted another key's signature")
	}
	if _, err := m.ProcessBounce(mailgunBody(mailgunTestKey, now.Add(-10*time.Minute), permanent)); err == nil {
		t.Fatal("accepted an old notification")
	}
	if _, err := m.ProcessBounce(mailgunBody(mailgunTestKey, now.Add(10*time.Minute), permanent)); err == nil {
		t.Fatal("accepted a notification from the future")
	}
	if _, err := m.ProcessBounce([]byte(`{"signature":`)); err == nil {
		t.Fatal("accepted malformed JSON")
	}

	if _, err := NewMailgun("  "); err == nil {
		t.Fatal("accepted an empty key")
	}
}
