package auth

import (
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	nets, e := ParseTrustedProxies("127.0.0.1/32,10.0.0.0/8")
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ peer, forwarded, want string }{{"203.0.113.8:1234", "198.51.100.4", "203.0.113.8"}, {"127.0.0.1:1234", "198.51.100.5, 10.1.2.3", "198.51.100.5"}, {"127.0.0.1:1234", "forged, 198.51.100.5", "198.51.100.5"}, {"127.0.0.1:1234", "bad", "127.0.0.1"}, {"127.0.0.1:1234", "", "127.0.0.1"}} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = tc.peer
		r.Header.Set("X-Forwarded-For", tc.forwarded)
		if got := ClientIP(r, nets); got != tc.want {
			t.Errorf("%s / %q: %s", tc.peer, tc.forwarded, got)
		}
	}
}
