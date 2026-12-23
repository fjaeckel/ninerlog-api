package email

import (
	"fmt"
	"html"
)

var deTemplates = templateSet{
	CredentialExpiry: func(p CredentialExpiryParams) (string, string) {
		subject := fmt.Sprintf("NinerLog: %s läuft in %d Tagen ab", p.CredentialType, p.DaysRemaining)
		body := fmt.Sprintf(`<h2>Nachweis-Ablaufwarnung</h2>
<p>Hallo %s,</p>
<p>Ihr <strong>%s</strong> läuft am <strong>%s</strong> ab (noch %d Tage).</p>
<p>Bitte erneuern Sie den Nachweis rechtzeitig, um die Gültigkeit aufrechtzuerhalten.</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName), html.EscapeString(p.CredentialType), html.EscapeString(p.ExpiryDate), p.DaysRemaining)
		return subject, body
	},

	RatingExpiry: func(p RatingExpiryParams) (string, string) {
		subject := fmt.Sprintf("NinerLog: %s %s Berechtigung läuft in %d Tagen ab", p.LicenseType, p.ClassType, p.DaysRemaining)
		body := fmt.Sprintf(`<h2>Berechtigungs-Ablaufwarnung</h2>
<p>Hallo %s,</p>
<p>Ihre <strong>%s %s</strong> Berechtigung läuft am <strong>%s</strong> ab.</p>
<p>Stellen Sie die erforderlichen Verlängerungsflüge oder die Befähigungsüberprüfung vor dem Ablauf sicher.</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName), html.EscapeString(p.LicenseType), html.EscapeString(p.ClassType), html.EscapeString(p.ExpiryDate))
		return subject, body
	},

	Revalidation: func(p RevalidationParams) (string, string) {
		subject := fmt.Sprintf("NinerLog: %s %s — Verlängerungsanforderungen erfordern Aufmerksamkeit", p.LicenseType, p.ClassType)
		body := fmt.Sprintf(`<h2>Verlängerungswarnung</h2>
<p>Hallo %s,</p>
<p>Ihre <strong>%s %s</strong> Berechtigungsgültigkeit erfordert Aufmerksamkeit: %s</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName), html.EscapeString(p.LicenseType), html.EscapeString(p.ClassType),
			html.EscapeString(renderCurrencyMessage(currencyMessagesDE, p.MessageKey, p.MessageParams)))
		return subject, body
	},

	CustomCurrency: func(p CustomCurrencyParams) (string, string) {
		if p.Expiring {
			subject := fmt.Sprintf("NinerLog: %s — läuft bald ab", p.RuleName)
			body := fmt.Sprintf(`<h2>Eigene Aktualität läuft ab</h2>
<p>Hallo %s,</p>
<p>Deine eigene Aktualitätsregel <strong>%s</strong> verfällt am <strong>%s</strong>, sofern du keine anrechenbaren Flüge einträgst.</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName), html.EscapeString(p.RuleName), html.EscapeString(p.ExpiresOn))
			return subject, body
		}
		subject := fmt.Sprintf("NinerLog: %s — nicht mehr aktuell", p.RuleName)
		body := fmt.Sprintf(`<h2>Eigene Aktualität abgelaufen</h2>
<p>Hallo %s,</p>
<p>Deine eigene Aktualitätsregel <strong>%s</strong> ist nicht mehr aktuell.</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName), html.EscapeString(p.RuleName))
		return subject, body
	},

	PassengerCurrency: func(p PassengerCurrencyParams) (string, string) {
		periodDE := "Tag"
		if p.Period == "night" {
			periodDE = "Nacht"
		}
		subject := fmt.Sprintf("NinerLog: %s %s-Passagiergültigkeit — %d weitere Landungen erforderlich", p.ClassType, periodDE, p.Remaining)
		body := fmt.Sprintf(`<h2>Passagier-Gültigkeitswarnung</h2>
<p>Hallo %s,</p>
<p>Ihre <strong>%s</strong> %s-Passagiergültigkeit erfordert Aufmerksamkeit.</p>
<p>Sie haben <strong>%d %s-Landungen</strong> in den letzten 90 Tagen. Sie benötigen <strong>%d weitere</strong> für die Passagiermitnahme.</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName), html.EscapeString(p.ClassType), periodDE, p.Landings, periodDE, p.Remaining)
		return subject, body
	},

	FlightReviewExpiry: func(p FlightReviewExpiryParams) (string, string) {
		subject := fmt.Sprintf("NinerLog: Flugüberprüfung läuft in %d Tagen ab", p.DaysRemaining)
		body := fmt.Sprintf(`<h2>Flugüberprüfungs-Ablaufwarnung</h2>
<p>Hallo %s,</p>
<p>Ihre Flugüberprüfung läuft am <strong>%s</strong> ab.</p>
<p>Absolvieren Sie eine Flugüberprüfung (14 CFR §61.56) vor dem Ablauf, um Ihre Flugberechtigung aufrechtzuerhalten.</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName), html.EscapeString(p.ExpiryDate))
		return subject, body
	},

	FlightReviewRequired: func(p FlightReviewRequiredParams) (string, string) {
		subject := "NinerLog: Flugüberprüfung erforderlich"
		body := fmt.Sprintf(`<h2>Flugüberprüfung erforderlich</h2>
<p>Hallo %s,</p>
<p>%s</p>
<p>Absolvieren Sie eine Flugüberprüfung (14 CFR §61.56), um Ihre Flugberechtigung wiederzuerlangen.</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName),
			html.EscapeString(renderCurrencyMessage(currencyMessagesDE, p.MessageKey, p.MessageParams)))
		return subject, body
	},

	VerifyEmail: func(p VerifyEmailParams) (string, string) {
		subject := "NinerLog: E-Mail-Adresse bestätigen"
		body := fmt.Sprintf(`<h2>Willkommen bei NinerLog</h2>
<p>Hallo %s,</p>
<p>Vielen Dank für Ihre Registrierung. Bitte bestätigen Sie Ihre E-Mail-Adresse, um Ihr Konto zu aktivieren:</p>
<p><a href="%s">E-Mail-Adresse bestätigen</a></p>
<p>Der Link ist 24 Stunden gültig. Wenn Sie kein NinerLog-Konto erstellt haben, können Sie diese E-Mail ignorieren.</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName), html.EscapeString(p.Link))
		return subject, body
	},

	VerificationReminder: func(p VerificationReminderParams) (string, string) {
		subject := "NinerLog: Bitte bestätigen Sie Ihre E-Mail-Adresse"
		body := fmt.Sprintf(`<h2>Ihr NinerLog-Konto ist noch nicht aktiv</h2>
<p>Hallo %s,</p>
<p>Ihre E-Mail-Adresse wurde noch nicht bestätigt, daher können Sie sich noch nicht anmelden.
Hier ist ein neuer Link:</p>
<p><a href="%s">E-Mail-Adresse bestätigen</a></p>
<p>Der Link ist %d Stunden gültig.</p>
<p><strong>Wird die Adresse nicht innerhalb von %d Tagen bestätigt, wird das Konto gelöscht.</strong>
Es bleibt nichts erhalten, und Sie können sich jederzeit erneut registrieren.</p>
<p>Wenn Sie kein NinerLog-Konto erstellt haben, brauchen Sie nichts zu tun — es wird von selbst entfernt.</p>
<p>— NinerLog</p>`,
			html.EscapeString(p.UserName), html.EscapeString(p.Link), p.LinkValidDays*24, p.DeletionDays)
		return subject, body
	},

	PasswordReset: func(p PasswordResetParams) (string, string) {
		subject := "NinerLog: Passwort zurücksetzen"
		twoFactorNote := ""
		if p.TwoFactorEnabled {
			twoFactorNote = `<p>Ihr Konto verwendet Zwei-Faktor-Authentifizierung. Zum Abschluss benötigen Sie
zusätzlich einen Code aus Ihrer Authenticator-App oder einen Ihrer Wiederherstellungscodes.
Das Zurücksetzen des Passworts schaltet die Zwei-Faktor-Authentifizierung nicht ab.</p>`
		}
		body := fmt.Sprintf(`<h2>Passwort zurücksetzen</h2>
<p>Hallo %s,</p>
<p>Sie haben das Zurücksetzen des Passworts für Ihr NinerLog-Konto angefordert.</p>
<p><a href="%s">Hier klicken, um das Passwort zurückzusetzen</a></p>
%s<p>Der Link ist 1 Stunde gültig. Falls Sie dies nicht angefordert haben, können Sie diese
E-Mail ignorieren — Ihr Passwort bleibt unverändert.</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName), html.EscapeString(p.Link), twoFactorNote)
		return subject, body
	},

	PasswordChanged: func(p PasswordChangedParams) (string, string) {
		subject := "NinerLog: Ihr Passwort wurde geändert"
		twoFactorNote := "<p>Für Ihr Konto ist keine Zwei-Faktor-Authentifizierung aktiviert. Aktivieren Sie sie in den Sicherheitseinstellungen, um Ihr Konto auch bei einem offengelegten Passwort zu schützen.</p>"
		if p.TwoFactorEnabled {
			twoFactorNote = "<p>Die Zwei-Faktor-Authentifizierung ist weiterhin für Ihr Konto aktiviert und wurde nicht verändert.</p>"
		}
		how := "in den Kontoeinstellungen"
		if p.ViaReset {
			how = "über einen Link zum Zurücksetzen"
		}
		passkeyNote := ""
		if p.PasskeyCount > 0 {
			passkeyNote = fmt.Sprintf("<p>Passkeys, mit denen weiterhin eine Anmeldung möglich ist: %d. Prüfen Sie sie in den Sicherheitseinstellungen und entfernen Sie alle, die Sie nicht kennen.</p>\n", p.PasskeyCount)
		}
		body := fmt.Sprintf(`<h2>Passwort geändert</h2>
<p>Hallo %s,</p>
<p>Das Passwort Ihres NinerLog-Kontos wurde soeben %s geändert.
Sie wurden auf allen Geräten abgemeldet.</p>
%s%s<p><strong>Falls Sie das nicht waren</strong>, setzen Sie Ihr Passwort umgehend erneut über die
Anmeldeseite zurück und wenden Sie sich an Ihren NinerLog-Administrator.</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName), how, twoFactorNote, passkeyNote)
		return subject, body
	},

	EmailChanged: func(p EmailChangedParams) (string, string) {
		subject := "NinerLog: Ihre E-Mail-Adresse wurde geändert"
		body := fmt.Sprintf(`<h2>E-Mail-Adresse geändert</h2>
<p>Hallo %s,</p>
<p>Die E-Mail-Adresse Ihres NinerLog-Kontos wurde soeben in den Kontoeinstellungen geändert.
Mit dieser Adresse ist keine Anmeldung mehr möglich.</p>
<p><strong>Falls Sie das nicht waren</strong>, wenden Sie sich umgehend an Ihren NinerLog-Administrator.</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName))
		return subject, body
	},

	TwoFactorDisabled: func(p TwoFactorDisabledParams) (string, string) {
		subject := "NinerLog: Zwei-Faktor-Authentifizierung wurde deaktiviert"
		body := fmt.Sprintf(`<h2>Zwei-Faktor-Authentifizierung deaktiviert</h2>
<p>Hallo %s,</p>
<p>Die Zwei-Faktor-Authentifizierung wurde soeben in Ihren Kontoeinstellungen deaktiviert. Bei der
Anmeldung wird kein Authenticator-Code mehr abgefragt, und Ihre Wiederherstellungscodes sind ungültig.</p>
<p><strong>Falls Sie das nicht waren</strong>, setzen Sie Ihr Passwort umgehend über die Anmeldeseite
zurück, aktivieren Sie die Zwei-Faktor-Authentifizierung erneut und wenden Sie sich an Ihren
NinerLog-Administrator.</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName))
		return subject, body
	},

	PasskeyAdded: func(p PasskeyAddedParams) (string, string) {
		subject := "NinerLog: Ihrem Konto wurde ein Passkey hinzugefügt"
		label := ""
		if p.Label != "" {
			label = fmt.Sprintf("<p>Name: <strong>%s</strong></p>\n", html.EscapeString(p.Label))
		}
		body := fmt.Sprintf(`<h2>Passkey hinzugefügt</h2>
<p>Hallo %s,</p>
<p>Mit einem neuen Passkey ist ab sofort die Anmeldung an Ihrem NinerLog-Konto möglich.</p>
%s<p><strong>Falls Sie das nicht waren</strong>, entfernen Sie den Passkey in den Sicherheitseinstellungen
und setzen Sie danach Ihr Passwort über die Anmeldeseite zurück. Das Zurücksetzen des Passworts
allein entfernt keine Passkeys.</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName), label)
		return subject, body
	},

	TwoFactorReset: func(p TwoFactorResetParams) (string, string) {
		subject := "NinerLog: Zwei-Faktor-Authentifizierung zurückgesetzt"
		body := fmt.Sprintf(`<h2>Zwei-Faktor-Authentifizierung zurückgesetzt</h2>
<p>Hallo %s,</p>
<p>Ein Administrator hat die Zwei-Faktor-Authentifizierung für Ihr NinerLog-Konto entfernt.
Ihr Passwort gilt weiterhin, bei der Anmeldung wird jedoch kein Authenticator-Code mehr
abgefragt, und Ihre bisherigen Wiederherstellungscodes sind ungültig.</p>
<p>Richten Sie die Zwei-Faktor-Authentifizierung in den Sicherheitseinstellungen erneut ein,
um den Schutz wiederherzustellen.</p>
<p><strong>Falls Sie das nicht veranlasst haben</strong>, wenden Sie sich an Ihren NinerLog-Administrator.</p>
<p>— NinerLog</p>`, html.EscapeString(p.UserName))
		return subject, body
	},

	SignatureRequest: func(p SignatureRequestParams) (string, string) {
		subject := fmt.Sprintf("NinerLog: %s bittet Sie, einen Logbucheintrag zu unterschreiben", p.OwnerName)
		body := fmt.Sprintf(`<h2>Logbuch-Unterschriftsanfrage</h2>
<p>%s (NinerLog-Konto: %s) bittet Sie, einen Logbucheintrag zu prüfen und zu unterschreiben:</p>
<p><strong>%s</strong></p>
<p><a href="%s">Prüfen und unterschreiben</a></p>
<p>Dieser Link läuft am %s ab. Falls Sie dies nicht erwartet haben, können Sie diese E-Mail ignorieren.</p>
<p style="color:#666;font-size:12px">Diese Anfrage wurde von einem NinerLog-Nutzer gesendet, nicht von NinerLog. Der
angezeigte Name wird von diesem Nutzer selbst gewählt und ist nicht verifiziert.
Unterschreiben Sie nur, wenn Sie die Konto-Adresse kennen und diese Anfrage
erwartet haben. NinerLog fragt Sie niemals nach einem Passwort.</p>
<p>— NinerLog</p>`, html.EscapeString(p.OwnerName), html.EscapeString(p.OwnerEmail), html.EscapeString(p.FlightSummary), html.EscapeString(p.Link), html.EscapeString(p.ExpiresAt))
		return subject, body
	},

	SignatureCompleted: func(p SignatureCompletedParams) (string, string) {
		subject := "NinerLog: Ihr Logbucheintrag wurde unterschrieben"
		body := fmt.Sprintf(`<h2>Unterschrift erfasst</h2>
<p>Hallo %s,</p>
<p><strong>%s</strong> hat Ihren Logbucheintrag unterschrieben:</p>
<p><strong>%s</strong></p>
<p>Dieser Eintrag ist nun gesperrt. Sie können die Unterschrift auf der Detailseite des Flugs widerrufen, falls Änderungen nötig sind (danach ist eine neue Unterschrift erforderlich).</p>
<p>— NinerLog</p>`, html.EscapeString(p.OwnerName), html.EscapeString(p.SignerName), html.EscapeString(p.FlightSummary))
		return subject, body
	},
}
