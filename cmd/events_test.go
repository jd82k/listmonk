package main

import (
	"bufio"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/knadh/listmonk/internal/events"
	"github.com/labstack/echo/v5"
)

// A proxy in front ends a stream that sends nothing (Nginx after 60 seconds, with 504), so the
// stream answers at once and then writes a comment when there are no events.
func TestEventStreamAnswersAndKeepsAlive(t *testing.T) {
	old := eventKeepAlive
	eventKeepAlive = 50 * time.Millisecond
	defer func() { eventKeepAlive = old }()

	a := &App{events: events.New(), log: log.New(io.Discard, "", 0)}
	e := echo.New()
	e.GET("/api/events", a.EventStream)
	srv := httptest.NewServer(e)
	defer srv.Close()

	// No events yet: the headers must come anyway, well before the client gives up.
	client := &http.Client{Timeout: 2 * time.Second}
	res, err := client.Get(srv.URL + "/api/events")
	if err != nil {
		t.Fatalf("no answer without events: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
	if got := res.Header.Get("X-Accel-Buffering"); got != "no" {
		t.Errorf("X-Accel-Buffering = %q, want no", got)
	}

	lines := make(chan string, 20)
	go func() {
		s := bufio.NewScanner(res.Body)
		for s.Scan() {
			lines <- s.Text()
		}
		close(lines)
	}()
	next := func() string {
		t.Helper()
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatal("stream ended")
			}
			return l
		case <-time.After(time.Second):
			t.Fatal("nothing written")
		}
		return ""
	}

	if l := next(); l != ": keep-alive" {
		t.Fatalf("first line %q, want the keep-alive comment", l)
	}

	// Events still come through between the keep-alives.
	if err := a.events.Publish(events.Event{Type: "error", Message: "boom"}); err != nil {
		t.Fatal(err)
	}
	for {
		l := next()
		if strings.HasPrefix(l, "data: ") {
			if !strings.Contains(l, `"message":"boom"`) {
				t.Fatalf("event %q", l)
			}
			break
		}
	}
}
