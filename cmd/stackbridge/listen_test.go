package main

import (
	"strings"
	"testing"
)

func TestCheckListen(t *testing.T) {
	tests := []struct {
		name        string
		addr, pass  string
		allowNoAuth bool
		wantErr     bool
	}{
		{"loopback v4", "127.0.0.1:8080", "", false, false},
		{"loopback range", "127.1.2.3:8080", "", false, false},
		{"localhost", "localhost:1", "", false, false},
		{"loopback v6", "[::1]:1", "", false, false},
		{"wildcard no password", ":8080", "", false, true},
		{"wildcard password", ":8080", "x", false, false},
		{"wildcard allow", ":8080", "", true, false},
		{"all interfaces no password", "0.0.0.0:8080", "", false, true},
		{"all interfaces password", "0.0.0.0:8080", "x", false, false},
		{"all interfaces allow", "0.0.0.0:8080", "", true, false},
		{"lan address", "192.168.1.5:80", "", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkListen(tt.addr, tt.pass, tt.allowNoAuth)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				want := "refusing to listen on " + tt.addr + " without STACKBRIDGE_PASSWORD; set a password or STACKBRIDGE_ALLOW_NO_AUTH=1"
				if err.Error() != want {
					t.Errorf("error text = %q", err)
				}
				if strings.Contains(err.Error(), tt.pass) && tt.pass != "" {
					t.Error("error leaks the password")
				}
			}
		})
	}
}
