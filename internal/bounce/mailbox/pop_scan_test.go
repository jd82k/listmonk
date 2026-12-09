package mailbox

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/knadh/listmonk/models"
)

// fakePOP is a POP3 server holding messages in memory. Deletions take effect
// when a session ends with QUIT, as in RFC 1939.
type fakePOP struct {
	mu    sync.Mutex
	msgs  [][]byte
	uids  []string
	uidl  bool
	retrs int

	// seen counts the messages marked read by RETR, as Dovecot does.
	seen int
	// failDele makes DELE fail after that many deletions in a session.
	failDele int
	// failQuit makes the connection drop at QUIT, so nothing is deleted.
	failQuit bool
}

func startPOP(t *testing.T, uidl bool, msgs ...[]byte) (*fakePOP, int) {
	t.Helper()
	f := &fakePOP{uidl: uidl}
	for i, m := range msgs {
		f.msgs = append(f.msgs, m)
		f.uids = append(f.uids, "uid-"+strconv.Itoa(i+1))
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f, ln.Addr().(*net.TCPAddr).Port
}

func (f *fakePOP) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.msgs)
}

func (f *fakePOP) downloads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.retrs
}

func (f *fakePOP) marked() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seen
}

func (f *fakePOP) serve(c net.Conn) {
	defer c.Close()
	f.mu.Lock()
	msgs := append([][]byte{}, f.msgs...)
	uids := append([]string{}, f.uids...)
	f.mu.Unlock()
	del := map[int]bool{}

	r := bufio.NewReader(c)
	fmt.Fprint(c, "+OK ready\r\n")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		arg := func() int {
			if len(fields) < 2 {
				return 0
			}
			n, _ := strconv.Atoi(fields[1])
			return n
		}
		switch strings.ToUpper(fields[0]) {
		case "USER", "PASS", "NOOP":
			fmt.Fprint(c, "+OK\r\n")
		case "STAT":
			fmt.Fprintf(c, "+OK %d 0\r\n", len(msgs)-len(del))
		case "UIDL":
			if !f.uidl {
				fmt.Fprint(c, "-ERR unknown command\r\n")
				continue
			}
			var b strings.Builder
			b.WriteString("+OK\r\n")
			for i, u := range uids {
				if !del[i+1] {
					fmt.Fprintf(&b, "%d %s\r\n", i+1, u)
				}
			}
			b.WriteString(".\r\n")
			io.WriteString(c, b.String())
		case "RETR", "TOP":
			n := arg()
			if n < 1 || n > len(msgs) || del[n] {
				fmt.Fprint(c, "-ERR no such message\r\n")
				continue
			}
			f.mu.Lock()
			f.retrs++
			if strings.EqualFold(fields[0], "RETR") {
				f.seen++
			}
			f.mu.Unlock()
			var b strings.Builder
			b.WriteString("+OK\r\n")
			body := strings.ReplaceAll(string(msgs[n-1]), "\r\n", "\n")
			for _, l := range strings.Split(strings.TrimSuffix(body, "\n"), "\n") {
				if strings.HasPrefix(l, ".") {
					l = "." + l
				}
				b.WriteString(l + "\r\n")
			}
			b.WriteString(".\r\n")
			io.WriteString(c, b.String())
		case "DELE":
			n := arg()
			if n < 1 || n > len(msgs) || del[n] {
				fmt.Fprint(c, "-ERR no such message\r\n")
				continue
			}
			if f.failDele > 0 && len(del) >= f.failDele {
				fmt.Fprint(c, "-ERR cannot delete\r\n")
				continue
			}
			del[n] = true
			fmt.Fprint(c, "+OK\r\n")
		case "RSET":
			del = map[int]bool{}
			fmt.Fprint(c, "+OK\r\n")
		case "QUIT":
			f.mu.Lock()
			if f.failQuit {
				f.mu.Unlock()
				return
			}
			var keepMsgs [][]byte
			var keepUIDs []string
			for i := range f.msgs {
				// The session numbered the messages it saw at its start.
				if i >= len(msgs) || !del[i+1] {
					keepMsgs = append(keepMsgs, f.msgs[i])
					keepUIDs = append(keepUIDs, f.uids[i])
				}
			}
			f.msgs, f.uids = keepMsgs, keepUIDs
			f.mu.Unlock()
			fmt.Fprint(c, "+OK bye\r\n")
			return
		default:
			fmt.Fprint(c, "-ERR unknown command\r\n")
		}
	}
}

func scanPOP(t *testing.T, p *POP, limit int) ([]models.Bounce, error) {
	t.Helper()
	ch := make(chan models.Bounce, 100)
	err := p.Scan(limit, ch)
	close(ch)
	var out []models.Bounce
	for b := range ch {
		out = append(out, b)
	}
	return out, err
}

func newTestPOP(port int) *POP {
	return NewPOP(Opt{Host: "127.0.0.1", Port: port, AuthProtocol: "userpass", Username: "bounces", Password: "secret"}, log.New(io.Discard, "", 0))
}

func TestPOPScan(t *testing.T) {
	// arf1 is a complaint about a message that is not listmonk's.
	srv, port := startPOP(t, true, readTestdata(t, "dsn1.eml"), []byte(nonBounce), readTestdata(t, "arf1.eml"), readTestdata(t, "arf2.eml"))
	p := newTestPOP(port)

	bounces, err := scanPOP(t, p, 0)
	if err != nil {
		t.Fatalf("Scan() error: %v", err)
	}
	if len(bounces) != 2 || bounces[0].Type != models.BounceTypeHard || bounces[1].Type != models.BounceTypeComplaint {
		t.Fatalf("got bounces %+v, want the dsn1 hard bounce and the arf2 complaint", bounces)
	}
	if bounces[0].Source != "127.0.0.1" {
		t.Errorf("bounce source = %q, want 127.0.0.1", bounces[0].Source)
	}
	if n := srv.count(); n != 2 {
		t.Fatalf("%d messages left, want 2", n)
	}
	if n := srv.marked(); n != 0 {
		t.Errorf("%d messages marked read, want 0 (downloaded with TOP)", n)
	}

	// The messages left are not downloaded again.
	retrs := srv.downloads()
	bounces, err = scanPOP(t, p, 0)
	if err != nil {
		t.Fatalf("second Scan() error: %v", err)
	}
	if len(bounces) != 0 || srv.downloads() != retrs {
		t.Errorf("second scan got %d bounces and %d downloads, want none", len(bounces), srv.downloads()-retrs)
	}
	if n := srv.count(); n != 2 {
		t.Errorf("%d messages left after the second scan, want 2", n)
	}
}

func TestPOPScanLimit(t *testing.T) {
	srv, port := startPOP(t, true, []byte(nonBounce), readTestdata(t, "dsn1.eml"))
	p := newTestPOP(port)

	// The oldest is not listmonk's: it is left, and the next scan reads the next one.
	if bounces, err := scanPOP(t, p, 1); err != nil || len(bounces) != 0 {
		t.Fatalf("first scan: got %+v, %v; want no bounces", bounces, err)
	}
	if bounces, err := scanPOP(t, p, 1); err != nil || len(bounces) != 1 {
		t.Fatalf("second scan: got %+v, %v; want the dsn1 bounce", bounces, err)
	}
	if n := srv.count(); n != 1 {
		t.Fatalf("%d messages left, want 1", n)
	}
}

func TestPOPScanDeleteFails(t *testing.T) {
	srv, port := startPOP(t, true, readTestdata(t, "dsn1.eml"), readTestdata(t, "arf2.eml"))
	srv.failDele = 1
	p := newTestPOP(port)

	// The second deletion is refused: that bounce is left, and not recorded.
	bounces, err := scanPOP(t, p, 0)
	if err != nil {
		t.Fatalf("Scan() error: %v", err)
	}
	if len(bounces) != 1 || bounces[0].Type != models.BounceTypeHard {
		t.Fatalf("got bounces %+v, want only the dsn1 bounce", bounces)
	}
	if n := srv.count(); n != 1 {
		t.Fatalf("%d messages left, want 1", n)
	}

	// The next scan records it, once.
	srv.mu.Lock()
	srv.failDele = 0
	srv.mu.Unlock()
	bounces, err = scanPOP(t, p, 0)
	if err != nil {
		t.Fatalf("second Scan() error: %v", err)
	}
	if len(bounces) != 1 || bounces[0].Type != models.BounceTypeComplaint {
		t.Fatalf("got bounces %+v, want only the arf2 complaint", bounces)
	}
	if n := srv.count(); n != 0 {
		t.Errorf("%d messages left, want 0", n)
	}
}

func TestPOPScanFails(t *testing.T) {
	srv, port := startPOP(t, true, readTestdata(t, "dsn1.eml"), readTestdata(t, "arf2.eml"))
	srv.failQuit = true

	// The session does not end with QUIT: nothing is deleted, nor recorded.
	bounces, err := scanPOP(t, newTestPOP(port), 0)
	if err == nil {
		t.Fatal("Scan() error = nil, want the QUIT error")
	}
	if len(bounces) != 0 {
		t.Fatalf("got %d bounces, want 0", len(bounces))
	}
	if n := srv.count(); n != 2 {
		t.Fatalf("%d messages left, want 2", n)
	}
}

func TestPOPScanNoUIDL(t *testing.T) {
	srv, port := startPOP(t, false, readTestdata(t, "dsn1.eml"), []byte(nonBounce))

	bounces, err := scanPOP(t, newTestPOP(port), 0)
	if err == nil || !strings.Contains(err.Error(), "UIDL") {
		t.Errorf("Scan() error = %v, want one naming UIDL", err)
	}
	if len(bounces) != 0 {
		t.Errorf("got %d bounces, want 0", len(bounces))
	}
	if n := srv.count(); n != 2 {
		t.Errorf("%d messages left, want 2 (untouched)", n)
	}
}

func TestTake(t *testing.T) {
	for name, tc := range map[string]struct {
		raw    []byte
		remove bool
		n      int
	}{
		"listmonk's bounce":                                    {readTestdata(t, "dsn1.eml"), true, 1},
		"another sender's complaint":                           {readTestdata(t, "arf1.eml"), false, 0},
		"a regular message":                                    {[]byte(nonBounce), false, 0},
		"a header named in the text":                           {[]byte(nonBounce + "Look: X-Listmonk-Subscriber: a4eec08a-4c6e-4c49-ba0b-54bb2a96d768\r\n"), false, 0},
		"listmonk's, plain text bounce":                        {[]byte("Return-Path: <>\r\nSubject: Undelivered\r\n\r\nX-Listmonk-Subscriber: a4eec08a-4c6e-4c49-ba0b-54bb2a96d768\r\n"), true, 1},
		"a mail system bounce without Return-Path":             {[]byte("From: Mail Delivery System <MAILER-DAEMON@mx.example.com>\r\nSubject: Undelivered\r\n\r\nX-Listmonk-Subscriber: a4eec08a-4c6e-4c49-ba0b-54bb2a96d768\r\n"), true, 1},
		"a bounce of a person's message forwarding listmonk's": {[]byte(forwardBounce), false, 0},
		"a person forwarding listmonk's message":               {[]byte("Return-Path: <someone@example.com>\r\nContent-Type: message/rfc822\r\n\r\nX-Listmonk-Subscriber: a4eec08a-4c6e-4c49-ba0b-54bb2a96d768\r\nSubject: Our newsletter\r\n\r\nHello\r\n"), false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			bounces, remove, _ := take(tc.raw)
			if remove != tc.remove || len(bounces) != tc.n {
				t.Errorf("take() = %d bounces, remove %v; want %d, %v", len(bounces), remove, tc.n, tc.remove)
			}
		})
	}
}

// forwardBounce is the bounce of a person's message that forwarded one of
// listmonk's as an attachment: the returned message is the person's.
const forwardBounce = "Return-Path: <>\r\n" +
	"From: MAILER-DAEMON@mx.example.com\r\n" +
	"Subject: Undelivered Mail Returned to Sender\r\n" +
	"MIME-Version: 1.0\r\n" +
	"Content-Type: multipart/report; report-type=delivery-status; boundary=\"r1\"\r\n" +
	"\r\n" +
	"--r1\r\n" +
	"Content-Type: text/plain\r\n" +
	"\r\n" +
	"Your message could not be delivered.\r\n" +
	"--r1\r\n" +
	"Content-Type: message/delivery-status\r\n" +
	"\r\n" +
	"Reporting-MTA: dns; mx.example.com\r\n" +
	"\r\n" +
	"Final-Recipient: rfc822; friend@example.org\r\n" +
	"Action: failed\r\n" +
	"Status: 5.1.1\r\n" +
	"--r1\r\n" +
	"Content-Type: message/rfc822\r\n" +
	"\r\n" +
	"From: Staff <noreply@example.com>\r\n" +
	"To: friend@example.org\r\n" +
	"Subject: Fwd: Our newsletter\r\n" +
	"MIME-Version: 1.0\r\n" +
	"Content-Type: multipart/mixed; boundary=\"f1\"\r\n" +
	"\r\n" +
	"--f1\r\n" +
	"Content-Type: text/plain\r\n" +
	"\r\n" +
	"Have a look.\r\n" +
	"--f1\r\n" +
	"Content-Type: message/rfc822\r\n" +
	"\r\n" +
	"X-Listmonk-Subscriber: a4eec08a-4c6e-4c49-ba0b-54bb2a96d768\r\n" +
	"Subject: Our newsletter\r\n" +
	"\r\n" +
	"Hello\r\n" +
	"--f1--\r\n" +
	"--r1--\r\n"
