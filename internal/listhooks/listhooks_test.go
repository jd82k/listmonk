package listhooks

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// Where the test server's redirects point, if anywhere.
var redirectTo string

type received struct {
	body      []byte
	signature string
}

func server(t *testing.T, statuses ...int) (*httptest.Server, chan received) {
	t.Helper()
	ch := make(chan received, 10)
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		ch <- received{body: b, signature: r.Header.Get("X-Listmonk-Signature")}
		i := int(atomic.AddInt32(&n, 1)) - 1
		if i < len(statuses) {
			if statuses[i] == http.StatusFound && redirectTo != "" {
				w.Header().Set("Location", redirectTo)
			}
			w.WriteHeader(statuses[i])
		}
	}))
	t.Cleanup(srv.Close)
	return srv, ch
}

func notifier(url, secret string) *Notifier {
	n := New(Opt{URL: url, Secret: secret}, log.New(io.Discard, "", 0))
	n.retries = []time.Duration{time.Millisecond, time.Millisecond}
	return n
}

func next(t *testing.T, ch chan received) received {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(2 * time.Second):
		t.Fatal("no notification received")
	}
	return received{}
}

func TestNotifySignsTheEvent(t *testing.T) {
	srv, ch := server(t)
	notifier(srv.URL, "secret").Notify(EventDeleted, []int{3, 4})

	r := next(t, ch)
	if r.signature != "sha256="+Sign("secret", r.body) {
		t.Fatalf("bad signature %q", r.signature)
	}
	var p Payload
	if err := json.Unmarshal(r.body, &p); err != nil {
		t.Fatal(err)
	}
	if p.Event != EventDeleted || len(p.ListIDs) != 2 || p.ListIDs[0] != 3 || p.ID == "" || p.OccurredAt.IsZero() {
		t.Fatalf("unexpected payload %+v", p)
	}
}

func TestNotifyRetriesTheSameEvent(t *testing.T) {
	var followed int32
	srv, ch := server(t, http.StatusInternalServerError, http.StatusFound)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&followed, 1)
	}))
	t.Cleanup(other.Close)
	redirectTo = other.URL
	t.Cleanup(func() { redirectTo = "" })
	notifier(srv.URL, "").Notify(EventCreated, []int{1})

	first, second, third := next(t, ch), next(t, ch), next(t, ch)
	if string(first.body) != string(second.body) || string(second.body) != string(third.body) {
		t.Fatal("a retry sent a different body")
	}
	if first.signature != "" {
		t.Fatal("signed without a secret")
	}
	select {
	case <-ch:
		t.Fatal("sent again after a success")
	case <-time.After(50 * time.Millisecond):
	}
	if atomic.LoadInt32(&followed) != 0 {
		t.Fatal("followed a redirect")
	}
}

func TestNotifyGivesUpAfterTheRetries(t *testing.T) {
	srv, ch := server(t, 500, 500, 500, 500)
	notifier(srv.URL, "").Notify(EventUpdated, []int{1})
	next(t, ch)
	next(t, ch)
	next(t, ch)
	select {
	case <-ch:
		t.Fatal("more attempts than retries allow")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestNothingWithoutURLOrLists(t *testing.T) {
	if New(Opt{}, log.New(io.Discard, "", 0)) != nil {
		t.Fatal("a notifier without a URL")
	}
	var n *Notifier
	n.Notify(EventCreated, []int{1})

	srv, ch := server(t)
	notifier(srv.URL, "").Notify(EventDeleted, nil)
	select {
	case <-ch:
		t.Fatal("sent with no lists")
	case <-time.After(50 * time.Millisecond):
	}
}
