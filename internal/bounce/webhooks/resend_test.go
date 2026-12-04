package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"testing"
	"time"

	"github.com/knadh/listmonk/models"
)

var resendTestKey = []byte("0123456789abcdef0123456789abcdef")

func resendSign(id, ts string, body []byte) string {
	mac := hmac.New(sha256.New, resendTestKey)
	mac.Write([]byte(id + "." + ts + "." + string(body)))
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestResend(t *testing.T) {
	r, err := NewResend("whsec_" + base64.StdEncoding.EncodeToString(resendTestKey))
	if err != nil {
		t.Fatal(err)
	}
	now := strconv.FormatInt(time.Now().Unix(), 10)

	bounced := []byte(`{"type":"email.bounced","created_at":"2026-12-04T10:00:00.000Z","data":{"email_id":"e1","to":["Jo <Jo@Example.com>"],"bounce":{"type":"Permanent","subType":"General","message":"no such user"}}}`)
	bs, err := r.ProcessBounce("msg_1", now, "v1,bm90IGl0 "+resendSign("msg_1", now, bounced), bounced)
	if err != nil || len(bs) != 1 || bs[0].Email != "jo@example.com" || bs[0].Type != models.BounceTypeHard || bs[0].Source != "resend" {
		t.Fatalf("permanent bounce: %v %+v", err, bs)
	}

	soft := []byte(`{"type":"email.bounced","data":{"to":"a@example.com","bounce":{"type":"Transient"}}}`)
	if bs, err := r.ProcessBounce("msg_2", now, resendSign("msg_2", now, soft), soft); err != nil || len(bs) != 1 || bs[0].Type != models.BounceTypeSoft {
		t.Fatalf("transient bounce: %v %+v", err, bs)
	}

	complaint := []byte(`{"type":"email.complained","data":{"to":["a@example.com"]}}`)
	if bs, err := r.ProcessBounce("msg_3", now, resendSign("msg_3", now, complaint), complaint); err != nil || len(bs) != 1 || bs[0].Type != models.BounceTypeComplaint {
		t.Fatalf("complaint: %v %+v", err, bs)
	}

	delivered := []byte(`{"type":"email.delivered","data":{"to":["a@example.com"]}}`)
	if bs, err := r.ProcessBounce("msg_4", now, resendSign("msg_4", now, delivered), delivered); err != nil || len(bs) != 0 {
		t.Fatalf("delivered: %v %+v", err, bs)
	}

	// Refused: a changed body, someone else's key, and a notification signed too long ago.
	if _, err := r.ProcessBounce("msg_1", now, resendSign("msg_1", now, bounced), complaint); err == nil {
		t.Fatal("accepted a changed body")
	}
	other, _ := NewResend(base64.StdEncoding.EncodeToString([]byte("another key, long enough")))
	if _, err := other.ProcessBounce("msg_1", now, resendSign("msg_1", now, bounced), bounced); err == nil {
		t.Fatal("accepted another key's signature")
	}
	old := strconv.FormatInt(time.Now().Add(-10*time.Minute).Unix(), 10)
	if _, err := r.ProcessBounce("msg_1", old, resendSign("msg_1", old, bounced), bounced); err == nil {
		t.Fatal("accepted an old notification")
	}

	if _, err := NewResend("whsec_"); err == nil {
		t.Fatal("accepted an empty secret")
	}
}
