package handlers

import (
	"context"
	"log/slog"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	emailpkg "github.com/fjaeckel/ninerlog-api/pkg/email"
	"github.com/google/uuid"
)

// securityEmailRecipient loads the account a security notice goes to, or nil
// when no mail can be sent.
func (h *APIHandler) securityEmailRecipient(ctx context.Context, userID uuid.UUID) *models.User {
	if h.emailSender == nil {
		return nil
	}
	user, err := h.authService.GetUserByID(ctx, userID)
	if err != nil {
		slog.Warn("failed to load recipient of security notice", "user_id", userID, "error", err)
		return nil
	}
	return user
}

// passkeyCount returns how many passkeys can sign in to the account.
func (h *APIHandler) passkeyCount(ctx context.Context, userID uuid.UUID) int {
	if h.webauthnService == nil {
		return 0
	}
	creds, err := h.webauthnService.ListCredentials(ctx, userID)
	if err != nil {
		slog.Warn("failed to count passkeys for security notice", "user_id", userID, "error", err)
		return 0
	}
	return len(creds)
}

// sendPasswordChangedEmail tells the account owner that their password was
// changed, viaReset when through an emailed reset link. Errors are swallowed.
func (h *APIHandler) sendPasswordChangedEmail(ctx context.Context, userID uuid.UUID, viaReset bool) {
	user := h.securityEmailRecipient(ctx, userID)
	if user == nil {
		return
	}
	subject, body := emailpkg.Templates(user.PreferredLocale).PasswordChanged(emailpkg.PasswordChangedParams{
		UserName:         user.Name,
		ViaReset:         viaReset,
		TwoFactorEnabled: user.TwoFactorEnabled,
		PasskeyCount:     h.passkeyCount(ctx, userID),
	})
	_ = h.emailSender.SendMessage(ctx, emailpkg.Message{
		To: user.Email, Subject: subject, HTMLBody: body, Type: emailpkg.TypePasswordChanged,
	})
}

// sendEmailChangedEmail tells the previous address that the account moved to
// another one. Errors are swallowed.
func (h *APIHandler) sendEmailChangedEmail(ctx context.Context, previousEmail, userName, locale string) {
	if h.emailSender == nil {
		return
	}
	subject, body := emailpkg.Templates(locale).EmailChanged(emailpkg.EmailChangedParams{UserName: userName})
	_ = h.emailSender.SendMessage(ctx, emailpkg.Message{
		To: previousEmail, Subject: subject, HTMLBody: body, Type: emailpkg.TypeEmailChanged,
	})
}

// sendTwoFactorDisabledEmail tells the account owner that 2FA was turned off.
// Errors are swallowed.
func (h *APIHandler) sendTwoFactorDisabledEmail(ctx context.Context, userID uuid.UUID) {
	user := h.securityEmailRecipient(ctx, userID)
	if user == nil {
		return
	}
	subject, body := emailpkg.Templates(user.PreferredLocale).TwoFactorDisabled(emailpkg.TwoFactorDisabledParams{UserName: user.Name})
	_ = h.emailSender.SendMessage(ctx, emailpkg.Message{
		To: user.Email, Subject: subject, HTMLBody: body, Type: emailpkg.TypeTwoFactorDisabled,
	})
}

// sendPasskeyAddedEmail tells the account owner that a passkey was registered.
// Errors are swallowed.
func (h *APIHandler) sendPasskeyAddedEmail(ctx context.Context, userID uuid.UUID, cred *models.WebAuthnCredential) {
	user := h.securityEmailRecipient(ctx, userID)
	if user == nil {
		return
	}
	label := ""
	assignIfSet(&label, cred.Label)
	subject, body := emailpkg.Templates(user.PreferredLocale).PasskeyAdded(emailpkg.PasskeyAddedParams{
		UserName: user.Name,
		Label:    label,
	})
	_ = h.emailSender.SendMessage(ctx, emailpkg.Message{
		To: user.Email, Subject: subject, HTMLBody: body, Type: emailpkg.TypePasskeyAdded,
	})
}
