package mailbox

import (
	"bufio"
	"bytes"
	"io"
	"mime"
	"regexp"
	"strings"

	"github.com/emersion/go-message/textproto"
	"github.com/knadh/listmonk/models"
)

// reOwn finds the header listmonk puts on every message it sends, naming its
// campaign or subscriber, in the copy of the message that a bounce carries.
var reOwn = regexp.MustCompile(`(?mi)^(?:` + models.EmailHeaderCampaignUUID + `|` + models.EmailHeaderSubscriberUUID + `):\s+?[a-z0-9\-]{36}`)

// take parses a message read from the mailbox and says whether to delete it.
// The mailbox may also get mail for people and other programs, whose bounces
// can name a subscriber's address too: only bounces of listmonk's own messages
// are taken and deleted. Every other message is left as it is, and so is one
// of listmonk's that cannot be parsed, for people to see.
func take(raw []byte) (bounces []models.Bounce, remove bool, err error) {
	if !isOwnBounce(raw) {
		return nil, false, nil
	}

	bounces, err = parseBounce(raw)
	if err != nil {
		return nil, false, err
	}
	return bounces, true, nil
}

// isOwnBounce says whether a message is an automatic report about one of
// listmonk's messages. A delivery or feedback report (multipart/report) is one
// when the copy of the message it returns carries listmonk's header: not when
// that message is a person's that forwards one of listmonk's. Another message
// is one when it was sent with an empty envelope sender, as bounces are, and
// listmonk's header is in its text. A person's message that forwards one of
// listmonk's, headers and all, is neither.
func isOwnBounce(raw []byte) bool {
	r := bufio.NewReader(bytes.NewReader(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})))
	h, err := textproto.ReadHeader(r)
	if err != nil {
		return false
	}

	ct, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err == nil && ct == "multipart/report" {
		return returnsOwn(r, params["boundary"])
	}

	if !isNullSender(h) {
		return false
	}
	return reOwn.Match(raw)
}

// returnsOwn says whether the report's part that returns the message, or its
// headers, carries listmonk's header.
func returnsOwn(body io.Reader, boundary string) bool {
	if boundary == "" {
		return false
	}
	mr := textproto.NewMultipartReader(body, boundary)
	for {
		p, err := mr.NextPart()
		if err != nil {
			return false
		}
		switch ct, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type")); ct {
		case "message/rfc822", "message/global", "text/rfc822-headers", "message/global-headers":
			// The parts are rarely transfer-encoded: base64 one would not be read.
			h, err := textproto.ReadHeader(bufio.NewReader(p))
			if err != nil && h.Len() == 0 {
				return false
			}
			var b bytes.Buffer
			if err := textproto.WriteHeader(&b, h); err != nil {
				return false
			}
			return reOwn.Match(b.Bytes())
		}
	}
}

// isNullSender says whether a message was sent with an empty envelope sender:
// the Return-Path is <> (or qmail's <#@[]>), or, when the mailbox does not
// record it, the message is from the mail system.
func isNullSender(h textproto.Header) bool {
	if h.Has("Return-Path") {
		rp := strings.TrimSpace(h.Get("Return-Path"))
		return rp == "<>" || rp == "<#@[]>"
	}
	from := strings.ToLower(h.Get("From"))
	return strings.Contains(from, "mailer-daemon@") || strings.Contains(from, "postmaster@")
}
