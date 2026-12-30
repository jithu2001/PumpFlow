package auth

import (
	"fmt"
	"testing"
)

func TestRateLimitByIPAndUsername(t *testing.T) {
	s := Service{}
	for i := 0; i < 10; i++ {
		if !s.allowed("192.0.2.1", fmt.Sprintf("user%d", i)) {
			t.Fatal("blocked too early")
		}
	}
	if s.allowed("192.0.2.1", "other") {
		t.Fatal("IP limit not enforced")
	}
	for i := 0; i < 20; i++ {
		if !s.allowed(fmt.Sprintf("198.51.100.%d", i), "target") {
			t.Fatalf("username blocked early %d", i)
		}
	}
	if s.allowed("203.0.113.1", "target") {
		t.Fatal("username limit not enforced")
	}
}
