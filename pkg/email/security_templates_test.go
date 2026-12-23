package email

import (
	"strings"
	"testing"
)

func TestPasskeyAdded_EscapesLabel(t *testing.T) {
	for _, locale := range []string{"en", "de"} {
		_, body := Templates(locale).PasskeyAdded(PasskeyAddedParams{UserName: "Ada", Label: "<b>key</b>"})
		if strings.Contains(body, "<b>") || !strings.Contains(body, "&lt;b&gt;key") {
			t.Errorf("%s: label not escaped: %s", locale, body)
		}
		if _, body = Templates(locale).PasskeyAdded(PasskeyAddedParams{UserName: "Ada"}); strings.Contains(body, "%!") || strings.Contains(body, "<strong></strong>") {
			t.Errorf("%s: empty label rendered: %s", locale, body)
		}
	}
}

func TestPasswordChanged_NamesTheRouteAndPasskeys(t *testing.T) {
	for locale, want := range map[string]struct{ reset, settings string }{
		"en": {"password reset link", "account settings"},
		"de": {"Link zum Zurücksetzen", "Kontoeinstellungen"},
	} {
		_, reset := Templates(locale).PasswordChanged(PasswordChangedParams{UserName: "Ada", ViaReset: true, PasskeyCount: 2})
		_, settings := Templates(locale).PasswordChanged(PasswordChangedParams{UserName: "Ada"})
		if !strings.Contains(reset, want.reset) || !strings.Contains(reset, ": 2.") {
			t.Errorf("%s reset body: %s", locale, reset)
		}
		if !strings.Contains(settings, want.settings) || strings.Contains(settings, "Passkey") {
			t.Errorf("%s settings body: %s", locale, settings)
		}
	}
}
