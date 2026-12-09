package email

import (
	"bufio"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/knadh/listmonk/models"
)

// fakeSMTP is an SMTP server that accepts every message, or rejects every one.
type fakeSMTP struct {
	ln     net.Listener
	reject atomic.Bool
	got    atomic.Int64
	wg     sync.WaitGroup
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.wg.Add(1)
			go f.serve(c)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return f
}

func (f *fakeSMTP) serve(c net.Conn) {
	defer f.wg.Done()
	defer c.Close()
	r := bufio.NewReader(c)
	w := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
	w("220 fake ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			w("250 fake")
		case strings.HasPrefix(cmd, "MAIL FROM"):
			if f.reject.Load() {
				w("550 Too many requests")
				continue
			}
			w("250 OK")
		case strings.HasPrefix(cmd, "RCPT TO"):
			w("250 OK")
		case cmd == "DATA":
			w("354 go on")
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
			}
			f.got.Add(1)
			w("250 queued")
		case cmd == "QUIT":
			w("221 bye")
			return
		default:
			w("250 OK")
		}
	}
}

func (f *fakeSMTP) server(id string) Server {
	host, port, _ := net.SplitHostPort(f.ln.Addr().String())
	s := Server{UUID: id, AuthProtocol: "none", TLSType: "none"}
	s.Host = host
	s.Port, _ = strconv.Atoi(port)
	s.MaxConns = 1
	s.IdleTimeout = 50 * time.Millisecond
	s.PoolWaitTimeout = time.Second
	return s
}

func msg(from string, campaign bool) models.Message {
	m := models.Message{From: from, To: []string{"to@example.com"}, Subject: "Hi", Body: []byte("Hi")}
	if campaign {
		m.Campaign = &models.Campaign{}
	}
	return m
}

func TestPush(t *testing.T) {
	f := newFakeSMTP(t)
	s := f.server("a")
	s.MaxMessageRetries = 1
	e, err := New(s)
	if err != nil {
		t.Fatal(err)
	}
	// Not closed: smtppool's Close waits a second. The fake server's listener
	// closes at the end of the test.
	if err := e.Push(msg("news@example.com", true)); err != nil || f.got.Load() != 1 {
		t.Fatalf("got %v, %d sent", err, f.got.Load())
	}
	f.reject.Store(true)
	if err := e.Push(msg("news@example.com", false)); err == nil {
		t.Fatal("want the server's error")
	}
}

func TestUnknownAuth(t *testing.T) {
	s := newFakeSMTP(t).server("a")
	s.AuthProtocol = "magic"
	if _, err := New(s); err == nil {
		t.Fatal("want an error for an unknown auth type")
	}
}
