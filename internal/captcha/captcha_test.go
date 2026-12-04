package captcha

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCapAsset(t *testing.T) {
	for endpoint, want := range map[string]string{
		"https://cap.example.com/0123456789/":     "https://cap.example.com/assets/widget.js",
		"https://cap.example.com/0123456789":      "https://cap.example.com/assets/widget.js",
		"https://example.com/cap/0123456789/":     "https://example.com/cap/assets/widget.js",
		" https://example.com/cap/0123456789/   ": "https://example.com/cap/assets/widget.js",
	} {
		if got := CapAsset(endpoint, "widget.js"); got != want {
			t.Errorf("CapAsset(%q) = %q, want %q", endpoint, got, want)
		}
	}
}

func TestVerifyCap(t *testing.T) {
	used := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Secret, Response string }
		if r.Method != http.MethodPost || r.URL.Path != "/0123456789/siteverify" ||
			json.NewDecoder(r.Body).Decode(&body) != nil || body.Secret != "sk-test" {
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"success":false}`))
			return
		}
		ok := body.Response == "good" && !used[body.Response]
		used[body.Response] = true
		json.NewEncoder(w).Encode(map[string]bool{"success": ok})
	}))
	defer srv.Close()

	var o Opt
	o.Cap.Enabled = true
	o.Cap.Endpoint = srv.URL + "/0123456789"
	o.Cap.Secret = "sk-test"
	c := New(o)

	if c.GetProvider() != ProviderCap {
		t.Fatalf("provider = %q, want cap", c.GetProvider())
	}
	if _, ok := c.Verify("good"); !ok {
		t.Error("a good token failed")
	}
	if _, ok := c.Verify("good"); ok {
		t.Error("a used token passed again")
	}
	if _, ok := c.Verify("bad"); ok {
		t.Error("a bad token passed")
	}

	o.Cap.Secret = "wrong"
	if _, ok := New(o).Verify("good"); ok {
		t.Error("a wrong secret passed")
	}

	o.Cap.Endpoint = "http://127.0.0.1:1/0123456789/"
	if _, ok := New(o).Verify("good"); ok {
		t.Error("an unreachable Cap server passed")
	}
}
