package main

import (
	"testing"
)

func TestTOTPKeyFromEnv(t *testing.T) {
	const validKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // 32 bytes, base64

	cases := []struct {
		name       string
		key        string
		allowPlain string
		oidc       bool
		wantAEAD   bool
		wantErr    bool
	}{
		{name: "valid key", key: validKey, wantAEAD: true},
		{name: "no key refused", wantErr: true},
		{name: "no key, opt-out", allowPlain: "true", wantAEAD: false},
		{name: "no key, opt-out must be exactly true", allowPlain: "1", wantErr: true},
		{name: "no key, opt-out false", allowPlain: "false", wantErr: true},
		{name: "no key in OIDC mode", oidc: true, wantAEAD: false},
		{name: "malformed key", key: "not-base64!", wantErr: true},
		{name: "short key", key: "c2hvcnQ=", wantErr: true},
		{name: "malformed key not excused by opt-out", key: "c2hvcnQ=", allowPlain: "true", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TOTP_ENCRYPTION_KEY", tc.key)
			t.Setenv("TOTP_ALLOW_PLAINTEXT", tc.allowPlain)

			aead, err := totpKeyFromEnv(tc.oidc)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if (aead != nil) != tc.wantAEAD {
				t.Errorf("aead present = %v, want %v", aead != nil, tc.wantAEAD)
			}
		})
	}
}
