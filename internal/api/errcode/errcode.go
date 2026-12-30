// Package errcode holds the machine-readable `code` values of the Error
// envelope. Clients branch on these, never on the English `error` sentence,
// so a value here is a published contract: never rename or reuse one.
//
// Every 401 carries a code, and the codes split into two kinds a client must
// treat differently:
//
//   - SessionInvalid: the bearer token or its session was refused. Refresh
//     once and replay; a second refusal ends the session.
//   - Everything else: a credential presented in the request itself was
//     refused (a password, passkey, sign-in code, refresh token, 2FA code or a
//     third-party storage credential). The session, if any, is untouched, so
//     refreshing cannot help and the client must not sign the user out —
//     except InvalidRefreshToken, which means the session cannot be renewed.
package errcode

const (
	// SessionInvalid — missing, malformed, expired or revoked access token,
	// or the account behind it is disabled or deleted.
	SessionInvalid = "session_invalid"

	// InvalidCredentials — the user's own password or passkey was refused
	// (login, change password, change email, delete account, disable 2FA,
	// add passkey, passkey login).
	InvalidCredentials = "invalid_credentials" // #nosec G101 -- a public error-code label sent to clients, not a credential.

	// InvalidRefreshToken — the refresh token is unknown, expired, revoked or
	// reused. The session cannot be renewed; sign in again.
	InvalidRefreshToken = "invalid_refresh_token"

	// InvalidSignInCode — the one-time OIDC hand-off code is unknown, used or
	// expired.
	InvalidSignInCode = "invalid_sign_in_code"

	// InvalidTwoFactorToken — the temporary 2FA challenge token from login is
	// invalid or expired; restart the login.
	InvalidTwoFactorToken = "invalid_two_factor_token"

	// TwoFactorRequired — the account has 2FA enabled and no code was given.
	TwoFactorRequired = "two_factor_required"

	// InvalidTwoFactorCode — the TOTP or recovery code was wrong.
	InvalidTwoFactorCode = "invalid_two_factor_code"

	// InvalidProviderCredentials — a cloud-backup provider (S3, WebDAV, …)
	// refused the credentials stored on the destination. Nothing about the
	// NinerLog session is wrong.
	InvalidProviderCredentials = "invalid_provider_credentials"
)

const (
	// AccountNotEmpty — a restore with mode=restore found data in the
	// account. Nothing was written.
	AccountNotEmpty = "account_not_empty"

	// ReplaceWouldDropAttachments — a restore with mode=replace found
	// document files or signed flights, which a backup does not carry.
	// Nothing was written.
	ReplaceWouldDropAttachments = "replace_would_drop_attachments"

	// BackupVersionUnsupported — the backup was written by a newer major
	// version of the payload than this server reads.
	BackupVersionUnsupported = "backup_version_unsupported"
)

const (
	// StrictModeRequired — a logbook certification was requested while
	// strict logbook mode is off.
	StrictModeRequired = "strict_mode_required"

	// CertificationInFuture — the certified-through date lies after today.
	CertificationInFuture = "certification_in_future"

	// CertificationBeforeLatest — the certified-through date is earlier than
	// the latest certification.
	CertificationBeforeLatest = "certification_before_latest"

	// CorrectionReasonRequired — an edit of a flight outside its draft
	// window, signed or certified, was sent without a correctionReason.
	CorrectionReasonRequired = "correction_reason_required"

	// OverrideExceedsCalculated — an overridden time is greater than the
	// calculated value under a licence that allows overrides only downward.
	OverrideExceedsCalculated = "override_exceeds_calculated"

	// UnknownAirport — an airport code is not in the airport database.
	UnknownAirport = "unknown_airport"

	// FlightChanged — a signature was completed against a hash of the signed
	// fields that no longer matches the flight. Nothing was recorded.
	FlightChanged = "flight_changed"
)

const (
	// RegistrationDisabled — self-service registration is switched off
	// (REGISTRATION_ENABLED=false).
	RegistrationDisabled = "registration_disabled"
)

const (
	// LegalAcceptanceRequired — the user has not accepted the current version of
	// every legal document, or registered without naming them.
	LegalAcceptanceRequired = "legal_acceptance_required"

	// LegalVersionOutdated — an acceptance named a version that is not the
	// current one. Nothing was recorded.
	LegalVersionOutdated = "legal_version_outdated"
)
