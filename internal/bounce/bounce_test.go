package bounce

import (
	"io"
	"log"
	"testing"

	"github.com/knadh/listmonk/models"
)

func TestSharedMailbox(t *testing.T) {
	box := func(host, user string) *models.ChannelMailbox {
		return &models.ChannelMailbox{Enabled: true, Type: "imap", Host: host, Port: 993, Username: user, ScanInterval: "15m"}
	}
	m := New(Opt{Channels: []Channel{
		{UUID: "a", Name: "a", Mailbox: box("imap.example.com", "bounces")},
		{UUID: "b", Name: "b", Mailbox: box("IMAP.example.com", "bounces")},
		{UUID: "c", Name: "c", Mailbox: box("imap.example.com", "other")},
	}}, &Queries{}, log.New(io.Discard, "", 0))

	if len(m.scanners) != 2 {
		t.Fatalf("expected 2 scanners, got %d", len(m.scanners))
	}
	if m.scanners[0].channel != "a, b" || m.scanners[1].channel != "c" {
		t.Fatalf("unexpected channels: %q, %q", m.scanners[0].channel, m.scanners[1].channel)
	}
}
