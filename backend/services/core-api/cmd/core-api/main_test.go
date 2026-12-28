package main

import (
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "172.18.0.2:4567"
	r.Header.Set("X-Forwarded-For", "192.0.2.3, 203.0.113.1")
	if clientIP(r, "prod") != "203.0.113.1" || clientIP(r, "dev") != "172.18.0.2" {
		t.Fatal("incorrect proxy handling")
	}
	r.RemoteAddr = "198.51.100.1:1234"
	if clientIP(r, "prod") != "198.51.100.1" {
		t.Fatal("trusted public peer")
	}
}
