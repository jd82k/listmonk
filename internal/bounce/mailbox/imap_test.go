package mailbox

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"io"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	"github.com/knadh/listmonk/models"
)

const nonBounce = "From: someone@example.com\r\n" +
	"To: bounces@example.com\r\n" +
	"Subject: Hello\r\n" +
	"Date: Mon, 07 Dec 2026 10:00:00 -0700\r\n" +
	"\r\n" +
	"Just a regular message.\r\n"

// startIMAP runs an in-memory IMAP server on a random local port with the
// given folders, each holding the given messages in order.
func startIMAP(t *testing.T, caps imap.CapSet, folders map[string][][]byte) (*imapmemserver.User, int) {
	return startIMAPTLS(t, caps, folders, "")
}

// startIMAPTLS is startIMAP with TLS: mode "starttls" offers STARTTLS and
// refuses login without it, "implicit" serves TLS from the first byte.
func startIMAPTLS(t *testing.T, caps imap.CapSet, folders map[string][][]byte, mode string) (*imapmemserver.User, int) {
	t.Helper()

	user := imapmemserver.NewUser("bounces", "secret")
	for name, msgs := range folders {
		if err := user.Create(name, nil); err != nil {
			t.Fatal(err)
		}
		for _, msg := range msgs {
			if _, err := user.Append(name, bytes.NewReader(msg), &imap.AppendOptions{}); err != nil {
				t.Fatal(err)
			}
		}
	}

	mem := imapmemserver.New()
	mem.AddUser(user)

	opt := &imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:         caps,
		InsecureAuth: mode == "",
		Logger:       log.New(io.Discard, "", 0),
	}
	if mode == "starttls" {
		opt.TLSConfig = selfSignedTLS(t)
	}
	srv := imapserver.New(opt)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if mode == "implicit" {
		ln = tls.NewListener(ln, selfSignedTLS(t))
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })

	return user, port
}

func selfSignedTLS(t *testing.T) *tls.Config {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
}

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newTestIMAP(port int, folder, password string) *IMAP {
	return NewIMAP(Opt{
		Host:         "127.0.0.1",
		Port:         port,
		AuthProtocol: "login",
		Username:     "bounces",
		Password:     password,
		Folder:       folder,
	}, log.New(io.Discard, "", 0))
}

// scanAll runs Scan and returns the bounces it sent.
func scanAll(t *testing.T, m *IMAP, limit int) ([]models.Bounce, error) {
	t.Helper()
	ch := make(chan models.Bounce, 100)
	err := m.Scan(limit, ch)
	close(ch)

	var out []models.Bounce
	for b := range ch {
		out = append(out, b)
	}
	return out, err
}

func countMessages(t *testing.T, user *imapmemserver.User, folder string) uint32 {
	t.Helper()
	st, err := user.Status(folder, &imap.StatusOptions{NumMessages: true})
	if err != nil {
		t.Fatal(err)
	}
	return *st.NumMessages
}

var (
	capsRev2 = imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIMAP4rev2: {}}
	capsRev1 = imap.CapSet{imap.CapIMAP4rev1: {}}
)

func TestIMAPScan(t *testing.T) {
	// IMAP4rev2 includes UIDPLUS (UID EXPUNGE); IMAP4rev1 alone falls back to EXPUNGE.
	for name, caps := range map[string]imap.CapSet{"uidplus": capsRev2, "expunge": capsRev1} {
		t.Run(name, func(t *testing.T) {
			user, port := startIMAP(t, caps, map[string][][]byte{
				"INBOX": {readTestdata(t, "dsn1.eml"), readTestdata(t, "arf1.eml"), []byte(nonBounce)},
			})

			bounces, err := scanAll(t, newTestIMAP(port, "", "secret"), 0)
			if err != nil {
				t.Fatalf("Scan() error: %v", err)
			}

			if len(bounces) != 2 {
				t.Fatalf("got %d bounces, want 2: %+v", len(bounces), bounces)
			}
			if bounces[0].Type != models.BounceTypeHard || bounces[0].SubscriberUUID != "a4eec08a-4c6e-4c49-ba0b-54bb2a96d768" {
				t.Errorf("dsn1 bounce = %+v, want a hard bounce for a4eec08a", bounces[0])
			}
			if bounces[1].Type != models.BounceTypeComplaint {
				t.Errorf("arf1 bounce type = %q, want %q", bounces[1].Type, models.BounceTypeComplaint)
			}
			for _, b := range bounces {
				if b.Source != "127.0.0.1" {
					t.Errorf("bounce source = %q, want 127.0.0.1", b.Source)
				}
			}

			if n := countMessages(t, user, "INBOX"); n != 0 {
				t.Errorf("%d messages left in INBOX, want 0", n)
			}
		})
	}
}

func TestIMAPScanLimit(t *testing.T) {
	user, port := startIMAP(t, capsRev2, map[string][][]byte{
		"INBOX": {readTestdata(t, "dsn1.eml"), readTestdata(t, "arf1.eml"), []byte(nonBounce)},
	})
	m := newTestIMAP(port, "", "secret")

	bounces, err := scanAll(t, m, 1)
	if err != nil {
		t.Fatalf("Scan() error: %v", err)
	}
	if len(bounces) != 1 || bounces[0].SubscriberUUID != "a4eec08a-4c6e-4c49-ba0b-54bb2a96d768" {
		t.Fatalf("got bounces %+v, want only the dsn1 bounce", bounces)
	}
	if n := countMessages(t, user, "INBOX"); n != 2 {
		t.Fatalf("%d messages left in INBOX, want 2", n)
	}

	// The next scan picks up the next oldest, the complaint.
	bounces, err = scanAll(t, m, 1)
	if err != nil {
		t.Fatalf("Scan() error: %v", err)
	}
	if len(bounces) != 1 || bounces[0].Type != models.BounceTypeComplaint {
		t.Fatalf("got bounces %+v, want only the arf1 complaint", bounces)
	}
	if n := countMessages(t, user, "INBOX"); n != 1 {
		t.Fatalf("%d messages left in INBOX, want 1", n)
	}
}

func TestIMAPScanFolder(t *testing.T) {
	user, port := startIMAP(t, capsRev2, map[string][][]byte{
		"INBOX":   {[]byte(nonBounce)},
		"Bounces": {readTestdata(t, "dsn1.eml")},
	})

	bounces, err := scanAll(t, newTestIMAP(port, "Bounces", "secret"), 0)
	if err != nil {
		t.Fatalf("Scan() error: %v", err)
	}
	if len(bounces) != 1 {
		t.Fatalf("got %d bounces, want 1", len(bounces))
	}
	if n := countMessages(t, user, "Bounces"); n != 0 {
		t.Errorf("%d messages left in Bounces, want 0", n)
	}
	if n := countMessages(t, user, "INBOX"); n != 1 {
		t.Errorf("%d messages left in INBOX, want 1 (untouched)", n)
	}
}

func TestIMAPScanErrors(t *testing.T) {
	user, port := startIMAP(t, capsRev2, map[string][][]byte{
		"INBOX": {readTestdata(t, "dsn1.eml")},
	})

	if _, err := scanAll(t, newTestIMAP(port, "", "wrong"), 0); err == nil {
		t.Error("Scan() with a wrong password: want an error, got nil")
	}

	if _, err := scanAll(t, newTestIMAP(port, "Missing", "secret"), 0); err == nil || !strings.Contains(err.Error(), "Missing") {
		t.Errorf("Scan() with a missing folder: got %v, want an error naming the folder", err)
	}

	if n := countMessages(t, user, "INBOX"); n != 1 {
		t.Errorf("%d messages left in INBOX, want 1 (untouched)", n)
	}
}

func TestIMAPScanEmpty(t *testing.T) {
	_, port := startIMAP(t, capsRev2, map[string][][]byte{"INBOX": nil})

	bounces, err := scanAll(t, newTestIMAP(port, "", "secret"), 0)
	if err != nil {
		t.Fatalf("Scan() error: %v", err)
	}
	if len(bounces) != 0 {
		t.Errorf("got %d bounces, want 0", len(bounces))
	}
}

func TestIMAPScanTLS(t *testing.T) {
	for _, mode := range []string{"starttls", "implicit"} {
		t.Run(mode, func(t *testing.T) {
			user, port := startIMAPTLS(t, capsRev2, map[string][][]byte{
				"INBOX": {readTestdata(t, "dsn1.eml")},
			}, mode)

			m := newTestIMAP(port, "", "secret")
			m.opt.TLSEnabled = mode == "implicit"

			// The certificate is self-signed, so verification must fail first.
			if _, err := scanAll(t, m, 0); err == nil {
				t.Fatal("Scan() with an unverifiable certificate: want an error, got nil")
			}

			m.opt.TLSSkipVerify = true
			bounces, err := scanAll(t, m, 0)
			if err != nil {
				t.Fatalf("Scan() error: %v", err)
			}
			if len(bounces) != 1 {
				t.Fatalf("got %d bounces, want 1", len(bounces))
			}
			if n := countMessages(t, user, "INBOX"); n != 0 {
				t.Errorf("%d messages left in INBOX, want 0", n)
			}
		})
	}
}
