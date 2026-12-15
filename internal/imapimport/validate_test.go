package imapimport

import (
	"context"
	"testing"
)

func TestValidateRemoteHost(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		host         string
		allowPrivate bool
		wantErr      bool
	}{
		{"203.0.113.10", false, false},
		{"127.0.0.1", false, true},
		{"127.0.0.1", true, false},
		{"10.0.0.5", false, true},
		{"10.0.0.5", true, false},
		{"169.254.169.254", false, true},
		{"169.254.169.254", true, true},
		{"::1", false, true},
		{"::1", true, false},
	}
	for _, tc := range cases {
		err := validateRemoteHost(ctx, tc.host, tc.allowPrivate)
		if tc.wantErr && err == nil {
			t.Errorf("validateRemoteHost(%q, %v) = nil, want an error", tc.host, tc.allowPrivate)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("validateRemoteHost(%q, %v) = %v, want nil", tc.host, tc.allowPrivate, err)
		}
	}
}

// The dialer must check the concrete address it connects to, not just the
// hostname at job-creation time: DNS can resolve differently later.
func TestImportDialerChecksTheConnectedIP(t *testing.T) {
	cases := []struct {
		name         string
		address      string
		allowPrivate bool
		wantErr      bool
	}{
		{"public", "203.0.113.10:993", false, false},
		{"loopback", "127.0.0.1:993", false, true},
		{"loopback allowed", "127.0.0.1:993", true, false},
		{"private", "10.0.0.5:993", false, true},
		{"metadata", "169.254.169.254:993", false, true},
		{"metadata never allowed", "169.254.169.254:993", true, true},
		{"ipv6 loopback", "[::1]:993", false, true},
	}
	for _, tc := range cases {
		dialer := newImportDialer("rebind.example", tc.allowPrivate)
		err := dialer.Control("tcp4", tc.address, nil)
		if tc.wantErr && err == nil {
			t.Errorf("%s: Control(%q) = nil, want an error", tc.name, tc.address)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("%s: Control(%q) = %v, want nil", tc.name, tc.address, err)
		}
	}
}
