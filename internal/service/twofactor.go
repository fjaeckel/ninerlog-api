package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/pkg/cryptoutil"
	"github.com/fjaeckel/ninerlog-api/pkg/hash"
	"github.com/fjaeckel/ninerlog-api/pkg/jwt"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/pquerna/otp/totp"
)

var (
	ErrTwoFactorAlreadyEnabled = errors.New("two-factor authentication is already enabled")
	ErrTwoFactorNotEnabled     = errors.New("two-factor authentication is not enabled")
	ErrInvalidTOTPCode         = errors.New("invalid TOTP code")
	ErrInvalid2FAToken         = errors.New("invalid two-factor token")
)

// encSecretPrefix marks a TOTP secret that is stored encrypted (AES-256-GCM).
// Secrets without this prefix are legacy plaintext and are read as-is.
const encSecretPrefix = "enc:v1:"

type TwoFactorService struct {
	userRepo   repository.UserRepository
	jwtManager *jwt.Manager
	// aead encrypts TOTP secrets at rest. When nil, secrets are stored as
	// plaintext (legacy behavior).
	aead *cryptoutil.AEAD
	// secrets finds and rewrites stored secrets by encoding; nil until
	// SetSecretStore.
	secrets repository.TwoFactorSecretRepository
}

// plaintextSecretBatch is how many stored secrets EncryptPlaintextSecrets
// reads per query.
const plaintextSecretBatch = 200

// ErrUnreadableSecrets is returned when encrypted secrets are stored but no
// key is configured.
var ErrUnreadableSecrets = errors.New("encrypted two-factor secrets are stored but no TOTP_ENCRYPTION_KEY is configured")

// ErrNoSecretStore is returned when a stored-secret operation runs before
// SetSecretStore.
var ErrNoSecretStore = errors.New("two-factor secret store not configured")

// NewTwoFactorService constructs the service. aead may be nil, in which case
// TOTP secrets are stored unencrypted (backward-compatible). Provide an AEAD
// (see cryptoutil) to encrypt secrets at rest.
func NewTwoFactorService(userRepo repository.UserRepository, jwtManager *jwt.Manager, aead *cryptoutil.AEAD) *TwoFactorService {
	return &TwoFactorService{
		userRepo:   userRepo,
		jwtManager: jwtManager,
		aead:       aead,
	}
}

// SetSecretStore attaches the store used to find and rewrite stored secrets.
func (s *TwoFactorService) SetSecretStore(store repository.TwoFactorSecretRepository) {
	s.secrets = store
}

// EncryptsSecrets reports whether secrets are encrypted at rest.
func (s *TwoFactorService) EncryptsSecrets() bool {
	return s.aead != nil
}

// EncryptPlaintextSecrets encrypts every stored secret still held in
// plaintext and returns how many it rewrote. A secret that changed since it
// was read is left to its new value. It does nothing without an AEAD.
func (s *TwoFactorService) EncryptPlaintextSecrets(ctx context.Context) (int, error) {
	if s.aead == nil {
		return 0, nil
	}
	if s.secrets == nil {
		return 0, ErrNoSecretStore
	}
	rewritten := 0
	after := uuid.Nil
	for {
		batch, err := s.secrets.ListWithoutPrefix(ctx, encSecretPrefix, after, plaintextSecretBatch)
		if err != nil {
			return rewritten, err
		}
		if len(batch) == 0 {
			return rewritten, nil
		}
		for _, stored := range batch {
			after = stored.UserID
			encrypted, err := s.encodeSecret(stored.Secret)
			if err != nil {
				return rewritten, err
			}
			ok, err := s.secrets.Replace(ctx, stored.UserID, stored.Secret, encrypted)
			if err != nil {
				return rewritten, err
			}
			if ok {
				rewritten++
			}
		}
	}
}

// CheckSecretsReadable returns ErrUnreadableSecrets, wrapped with the count,
// when no AEAD is configured and encrypted secrets are stored.
func (s *TwoFactorService) CheckSecretsReadable(ctx context.Context) error {
	if s.aead != nil {
		return nil
	}
	if s.secrets == nil {
		return ErrNoSecretStore
	}
	n, err := s.secrets.CountWithPrefix(ctx, encSecretPrefix)
	if err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("%w: %d stored; restore the key they were encrypted with", ErrUnreadableSecrets, n)
	}
	return nil
}

// CountPlaintextSecrets counts stored secrets not encrypted at rest.
func (s *TwoFactorService) CountPlaintextSecrets(ctx context.Context) (int, error) {
	if s.secrets == nil {
		return 0, ErrNoSecretStore
	}
	return s.secrets.CountWithoutPrefix(ctx, encSecretPrefix)
}

// encodeSecret returns the value to persist for a TOTP secret: an encrypted,
// prefixed blob when an AEAD is configured, otherwise the plaintext (legacy).
func (s *TwoFactorService) encodeSecret(plaintext string) (string, error) {
	if s.aead == nil {
		return plaintext, nil
	}
	ciphertext, nonce, err := s.aead.Encrypt([]byte(plaintext))
	if err != nil {
		return "", fmt.Errorf("encrypt 2FA secret: %w", err)
	}
	blob := append(append([]byte{}, nonce...), ciphertext...)
	return encSecretPrefix + base64.StdEncoding.EncodeToString(blob), nil
}

// decodeSecret returns the plaintext TOTP secret from a stored value. Values
// without encSecretPrefix are treated as legacy plaintext.
func (s *TwoFactorService) decodeSecret(stored string) (string, error) {
	if !strings.HasPrefix(stored, encSecretPrefix) {
		return stored, nil // legacy plaintext secret
	}
	if s.aead == nil {
		return "", errors.New("2FA secret is encrypted but no encryption key is configured")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, encSecretPrefix))
	if err != nil {
		return "", fmt.Errorf("decode 2FA secret: %w", err)
	}
	if len(raw) < cryptoutil.NonceSize {
		return "", errors.New("malformed encrypted 2FA secret")
	}
	nonce := raw[:cryptoutil.NonceSize]
	ciphertext := raw[cryptoutil.NonceSize:]
	plaintext, err := s.aead.Decrypt(ciphertext, nonce)
	if err != nil {
		return "", fmt.Errorf("decrypt 2FA secret: %w", err)
	}
	return string(plaintext), nil
}

// SetupTOTP generates a new TOTP secret for a user (does not enable 2FA yet)
func (s *TwoFactorService) SetupTOTP(ctx context.Context, userID uuid.UUID) (string, string, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return "", "", err
	}

	if user.TwoFactorEnabled {
		return "", "", ErrTwoFactorAlreadyEnabled
	}

	// Generate TOTP key
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      "NinerLog",
		AccountName: user.Email,
		Period:      30,
		Digits:      6,
	})
	if err != nil {
		return "", "", fmt.Errorf("failed to generate TOTP key: %w", err)
	}

	// Store the secret (not yet enabled), encrypted at rest when a key is set.
	secret := key.Secret()
	stored, err := s.encodeSecret(secret)
	if err != nil {
		return "", "", err
	}
	user.TwoFactorSecret = &stored
	user.UpdatedAt = time.Now()
	if err := s.userRepo.Update(ctx, user); err != nil {
		return "", "", err
	}

	// Return the plaintext secret + otpauth URL to the caller for QR display.
	return secret, key.URL(), nil
}

// VerifyAndEnable verifies a TOTP code and enables 2FA, returning recovery codes
func (s *TwoFactorService) VerifyAndEnable(ctx context.Context, userID uuid.UUID, code string) ([]string, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}

	if user.TwoFactorEnabled {
		return nil, ErrTwoFactorAlreadyEnabled
	}

	if user.TwoFactorSecret == nil {
		return nil, errors.New("2FA setup not started — call setup first")
	}

	// Verify the code against the stored secret (decrypting it first if needed).
	secret, err := s.decodeSecret(*user.TwoFactorSecret)
	if err != nil {
		return nil, err
	}
	valid := totp.Validate(code, secret)
	if !valid {
		return nil, ErrInvalidTOTPCode
	}

	// Generate recovery codes
	recoveryCodes, hashedCodes, err := generateRecoveryCodes(8)
	if err != nil {
		return nil, err
	}

	// Enable 2FA
	user.TwoFactorEnabled = true
	user.RecoveryCodes = pq.StringArray(hashedCodes)
	user.UpdatedAt = time.Now()
	if err := s.userRepo.Update(ctx, user); err != nil {
		return nil, err
	}

	return recoveryCodes, nil
}

// Disable disables 2FA for a user after password verification
func (s *TwoFactorService) Disable(ctx context.Context, userID uuid.UUID, password string) error {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return err
	}

	if !user.TwoFactorEnabled {
		return ErrTwoFactorNotEnabled
	}

	// Verify password
	if err := hash.ComparePassword(user.PasswordHash, password); err != nil {
		return ErrInvalidCredentials
	}

	// Disable 2FA
	user.TwoFactorEnabled = false
	user.TwoFactorSecret = nil
	user.RecoveryCodes = nil
	user.UpdatedAt = time.Now()
	return s.userRepo.Update(ctx, user)
}

// ValidateTOTP validates a TOTP code or recovery code for a user. It shares
// the per-account lockout with password login: a locked account is rejected
// with ErrAccountLocked, every attempt counts toward the lockout, and a
// successful validation resets the counter.
func (s *TwoFactorService) ValidateTOTP(ctx context.Context, userID uuid.UUID, code string) (bool, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return false, err
	}

	if !user.TwoFactorEnabled || user.TwoFactorSecret == nil {
		return false, ErrTwoFactorNotEnabled
	}

	// Try TOTP code first (decrypting the stored secret if needed).
	secret, err := s.decodeSecret(*user.TwoFactorSecret)
	if err != nil {
		return false, err
	}
	// Each code attempt is counted before it is checked; a locked account
	// gets no attempt.
	now := time.Now()
	claimed, err := s.userRepo.ClaimLoginAttempt(ctx, userID, now, maxFailedLoginAttempts, now.Add(accountLockDuration))
	if err != nil {
		return false, err
	}
	if !claimed {
		return false, ErrAccountLocked
	}

	if totp.Validate(code, secret) {
		s.resetFailedAttempts(ctx, user)
		return true, nil
	}

	// Try recovery codes: identify the candidate by bcrypt compare, then
	// consume it via an atomic conditional UPDATE.
	code = strings.TrimSpace(strings.ToLower(code))
	for _, hashedCode := range user.RecoveryCodes {
		if hash.ComparePassword(hashedCode, code) != nil {
			continue
		}
		consumed, err := s.userRepo.ConsumeRecoveryCode(ctx, user.ID, hashedCode)
		if err != nil {
			return false, err
		}
		if !consumed {
			// Another request consumed this code first; treat it as invalid.
			break
		}
		s.resetFailedAttempts(ctx, user)
		return true, nil
	}

	return false, nil
}

// resetFailedAttempts clears the failed-attempt counter after a successful 2FA
// validation, including the attempt that validation itself counted.
func (s *TwoFactorService) resetFailedAttempts(ctx context.Context, user *models.User) {
	if err := s.userRepo.ResetFailedLoginAttempts(ctx, user.ID); err != nil {
		slog.Warn("failed to reset login attempts", "user_id", user.ID, "error", err)
	}
}

// IsEnabled checks if 2FA is enabled for a user
func (s *TwoFactorService) IsEnabled(ctx context.Context, userID uuid.UUID) (bool, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return false, err
	}
	return user.TwoFactorEnabled, nil
}

func generateRecoveryCodes(count int) ([]string, []string, error) {
	plainCodes := make([]string, count)
	hashedCodes := make([]string, count)

	for i := 0; i < count; i++ {
		bytes := make([]byte, 5)
		if _, err := rand.Read(bytes); err != nil {
			return nil, nil, err
		}
		code := hex.EncodeToString(bytes)
		plainCodes[i] = code[:5] + "-" + code[5:]

		hashed, err := hash.HashPassword(plainCodes[i])
		if err != nil {
			return nil, nil, err
		}
		hashedCodes[i] = hashed
	}

	return plainCodes, hashedCodes, nil
}
