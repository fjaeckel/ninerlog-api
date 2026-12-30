package email

import (
	"context"
	"errors"
	"net/textproto"
	"os"
	"strings"
	"testing"
)

func TestLoadSMTPConfig_Defaults(t *testing.T) {
	for _, k := range []string{"SMTP_HOST", "SMTP_PORT", "SMTP_USERNAME", "SMTP_PASSWORD", "SMTP_FROM"} {
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}

	cfg := LoadSMTPConfig()
	if cfg.Host != "" {
		t.Errorf("Host = %q, want empty", cfg.Host)
	}
	if cfg.Port != "587" {
		t.Errorf("Port = %q, want 587", cfg.Port)
	}
	if cfg.Username != "" {
		t.Errorf("Username = %q, want empty", cfg.Username)
	}
	if cfg.From != "noreply@ninerlog.com" {
		t.Errorf("From = %q, want noreply@ninerlog.com", cfg.From)
	}
}

func TestLoadSMTPConfig_FromEnv(t *testing.T) {
	t.Setenv("SMTP_HOST", "smtp.example.com")
	t.Setenv("SMTP_PORT", "465")
	t.Setenv("SMTP_USERNAME", "user@example.com")
	t.Setenv("SMTP_PASSWORD", "secret")
	t.Setenv("SMTP_FROM", "admin@example.com")

	cfg := LoadSMTPConfig()
	if cfg.Host != "smtp.example.com" {
		t.Errorf("Host = %q, want smtp.example.com", cfg.Host)
	}
	if cfg.Port != "465" {
		t.Errorf("Port = %q, want 465", cfg.Port)
	}
	if cfg.Username != "user@example.com" {
		t.Errorf("Username = %q, want user@example.com", cfg.Username)
	}
}

func TestIsConfigured_NotConfigured(t *testing.T) {
	cfg := &SMTPConfig{}
	if cfg.IsConfigured() {
		t.Error("IsConfigured() = true for empty config")
	}
}

func TestIsConfigured_FullyConfigured(t *testing.T) {
	cfg := &SMTPConfig{Host: "smtp.example.com", Username: "user"}
	if !cfg.IsConfigured() {
		t.Error("IsConfigured() = false for configured SMTP")
	}
}

func TestIsConfigured_OnlyHost(t *testing.T) {
	// Host-only is valid — supports test SMTP servers (MailPit) without auth
	cfg := &SMTPConfig{Host: "smtp.example.com"}
	if !cfg.IsConfigured() {
		t.Error("IsConfigured() = false with host set (host-only is valid for auth-less SMTP)")
	}
}

func TestIsConfigured_OnlyUsername(t *testing.T) {
	// Username without host is NOT valid
	cfg := &SMTPConfig{Username: "user"}
	if cfg.IsConfigured() {
		t.Error("IsConfigured() = true with only username set (no host)")
	}
}

func TestNewSender(t *testing.T) {
	cfg := &SMTPConfig{Host: "smtp.example.com", Port: "587"}
	sender := NewSender(cfg)
	if sender == nil {
		t.Error("NewSender() returned nil")
	}
}

func TestSend_DryRun(t *testing.T) {
	cfg := &SMTPConfig{}
	sender := NewSender(cfg)
	err := sender.Send("test@example.com", "Test Subject", "<p>Hello</p>")
	if err != nil {
		t.Errorf("Send() dry-run error = %v, want nil", err)
	}
}

func TestGetEnv_WithValue(t *testing.T) {
	t.Setenv("TEST_SMTP_VAR", "custom_value")
	val := getEnv("TEST_SMTP_VAR", "default")
	if val != "custom_value" {
		t.Errorf("getEnv() = %q, want custom_value", val)
	}
}

func TestGetEnv_WithDefault(t *testing.T) {
	if err := os.Unsetenv("TEST_SMTP_MISSING"); err != nil {
		t.Fatal(err)
	}
	val := getEnv("TEST_SMTP_MISSING", "default_val")
	if val != "default_val" {
		t.Errorf("getEnv() = %q, want default_val", val)
	}
}

func TestSend_DryRun_RejectsInjectionAttempt(t *testing.T) {
	cfg := &SMTPConfig{}
	sender := NewSender(cfg)
	// CRLF in the recipient address must be rejected by mail.ParseAddress
	// before any SMTP interaction (CWE-640).
	err := sender.Send("test@example.com\r\nBcc: evil@example.com", "Subject\r\nBcc: evil", "<p>Hello</p>")
	if err == nil {
		t.Error("Send() with CRLF-injected recipient should return an error")
	}
}

func TestSend_DryRun_RejectsInvalidAddress(t *testing.T) {
	cfg := &SMTPConfig{}
	sender := NewSender(cfg)
	if err := sender.Send("not-an-email", "Subject", "<p>Hello</p>"); err == nil {
		t.Error("Send() with malformed recipient should return an error")
	}
}

func TestSanitizeMessageBody_RemovesASCIIControlCharacters(t *testing.T) {
	body := "<p>Hello</p>\r\n\t\x00"
	want := "<p>Hello</p>"

	if got := sanitizeMessageBody(body); got != want {
		t.Fatalf("sanitizeMessageBody() = %q, want %q", got, want)
	}
}

func TestRedactAddress(t *testing.T) {
	got := redactAddress("550 5.1.1 <Pilot+x@Example.com>: user unknown", "pilot+x@example.com")
	if want := "550 5.1.1 <[recipient]>: user unknown"; got != want {
		t.Errorf("redactAddress() = %q, want %q", got, want)
	}
}

func TestFail_ReturnsErrorWithoutRecipient(t *testing.T) {
	cause := &textproto.Error{Code: 450, Msg: "<pilot@example.com>: greylisted"}
	err := (&Sender{}).fail(context.Background(), "pilot@example.com", "test", &SendError{Status: StatusSoftBounce, Code: 450, Err: cause})
	if strings.Contains(err.Error(), "pilot@example.com") {
		t.Errorf("error names the recipient: %v", err)
	}
	var reply *textproto.Error
	if !errors.As(err, &reply) {
		t.Error("the cause is no longer in the chain")
	}
}
