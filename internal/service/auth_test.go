package service_test

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/models"
	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/fjaeckel/ninerlog-api/pkg/hash"
	"github.com/fjaeckel/ninerlog-api/pkg/jwt"
	"github.com/google/uuid"
)

// Mock repositories for testing
type mockUserRepo struct {
	users map[string]*models.User
	// reminders records when each account was sent its verification reminder.
	reminders map[uuid.UUID]time.Time
	// oidcLinked marks accounts that authenticate through a provider. The
	// production queries exclude them in SQL; the mock excludes them here.
	oidcLinked map[uuid.UUID]bool
	// touches records every TouchLastActive call.
	touches []uuid.UUID
}

func newMockUserRepo() *mockUserRepo {
	return &mockUserRepo{
		users:      make(map[string]*models.User),
		reminders:  make(map[uuid.UUID]time.Time),
		oidcLinked: make(map[uuid.UUID]bool),
	}
}

// reapable mirrors the guards in postgres.unverifiedAccountGuards: an account
// only counts as a dead signup if it is unverified, has never logged in, and is
// not linked to an identity provider.
func (m *mockUserRepo) reapable(u *models.User) bool {
	return !u.EmailVerified && u.LastLoginAt == nil && !m.oidcLinked[u.ID]
}

func (m *mockUserRepo) ListUnverifiedForReminder(_ context.Context, createdBefore time.Time, limit int) ([]*models.User, error) {
	var out []*models.User
	for _, u := range m.users {
		if _, reminded := m.reminders[u.ID]; reminded {
			continue
		}
		if m.reapable(u) && u.CreatedAt.Before(createdBefore) {
			out = append(out, u)
		}
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (m *mockUserRepo) MarkVerificationReminderSent(_ context.Context, id uuid.UUID, at time.Time) error {
	for _, u := range m.users {
		if u.ID == id {
			if _, already := m.reminders[id]; already {
				// Matches the guarded UPDATE: a second stamp affects no rows.
				return repository.ErrNotFound
			}
			m.reminders[id] = at
			return nil
		}
	}
	return repository.ErrNotFound
}

func (m *mockUserRepo) DeleteUnverifiedRemindedBefore(_ context.Context, remindedBefore time.Time) (int64, error) {
	var deleted int64
	for email, u := range m.users {
		remindedAt, reminded := m.reminders[u.ID]
		if !reminded || !remindedAt.Before(remindedBefore) {
			continue
		}
		if !m.reapable(u) {
			continue
		}
		delete(m.users, email)
		delete(m.reminders, u.ID)
		deleted++
	}
	return deleted, nil
}

func (m *mockUserRepo) Create(ctx context.Context, user *models.User) error {
	if _, exists := m.users[user.Email]; exists {
		return service.ErrUserAlreadyExists
	}
	user.ID = uuid.New()
	user.CreatedAt = time.Now()
	user.UpdatedAt = time.Now()
	// Auto-verify users; email-verification tests reset this flag on the
	// stored user before calling Login.
	user.EmailVerified = true
	m.users[user.Email] = user
	return nil
}

func (m *mockUserRepo) GetByEmail(ctx context.Context, email string) (*models.User, error) {
	user, exists := m.users[email]
	if !exists {
		return nil, repository.ErrNotFound
	}
	return user, nil
}

func (m *mockUserRepo) GetByID(ctx context.Context, id uuid.UUID) (*models.User, error) {
	for _, user := range m.users {
		if user.ID == id {
			return user, nil
		}
	}
	return nil, repository.ErrNotFound
}

func (m *mockUserRepo) Update(ctx context.Context, user *models.User) error {
	for _, u := range m.users {
		if u.ID == user.ID {
			m.users[user.Email] = user
			return nil
		}
	}
	return repository.ErrNotFound
}

func (m *mockUserRepo) Delete(ctx context.Context, id uuid.UUID) error {
	for email, user := range m.users {
		if user.ID == id {
			delete(m.users, email)
			return nil
		}
	}
	return repository.ErrNotFound
}

func (*mockUserRepo) ClaimReauthAttempt(context.Context, uuid.UUID, time.Time, int, time.Time) (bool, error) {
	return true, nil
}
func (*mockUserRepo) ResetReauthAttempts(context.Context, uuid.UUID) error { return nil }
func (*mockUserRepo) ClaimLoginAttempt(context.Context, uuid.UUID, time.Time, int, time.Time) (bool, error) {
	return true, nil
}

func (m *mockUserRepo) ResetFailedLoginAttempts(ctx context.Context, id uuid.UUID) error {
	return nil
}

func (m *mockUserRepo) TouchLastActive(_ context.Context, id uuid.UUID, _ time.Time, _ time.Duration) error {
	m.touches = append(m.touches, id)
	return nil
}

func (m *mockUserRepo) UpdateLastLogin(ctx context.Context, id uuid.UUID, at time.Time) error {
	for _, u := range m.users {
		if u.ID == id {
			stamp := at
			u.LastLoginAt = &stamp
			u.UpdatedAt = at
			return nil
		}
	}
	return repository.ErrNotFound
}

func (m *mockUserRepo) MarkEmailVerified(ctx context.Context, id uuid.UUID) error {
	for _, u := range m.users {
		if u.ID == id {
			u.EmailVerified = true
			return nil
		}
	}
	return repository.ErrNotFound
}

type mockEmailVerificationRepo struct {
	tokens map[string]*models.EmailVerificationToken
}

func newMockEmailVerificationRepo() *mockEmailVerificationRepo {
	return &mockEmailVerificationRepo{tokens: make(map[string]*models.EmailVerificationToken)}
}

func (m *mockEmailVerificationRepo) Create(ctx context.Context, token *models.EmailVerificationToken) error {
	token.ID = uuid.New()
	token.CreatedAt = time.Now()
	m.tokens[token.TokenHash] = token
	return nil
}

func (m *mockEmailVerificationRepo) GetByTokenHash(ctx context.Context, tokenHash string) (*models.EmailVerificationToken, error) {
	t, ok := m.tokens[tokenHash]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return t, nil
}

func (m *mockEmailVerificationRepo) MarkAsUsed(ctx context.Context, tokenHash string) error {
	t, ok := m.tokens[tokenHash]
	if !ok {
		return repository.ErrNotFound
	}
	t.Used = true
	return nil
}

func (m *mockEmailVerificationRepo) DeleteForUser(ctx context.Context, userID uuid.UUID) error {
	for h, t := range m.tokens {
		if t.UserID == userID {
			delete(m.tokens, h)
		}
	}
	return nil
}

func (m *mockEmailVerificationRepo) DeleteExpired(ctx context.Context) error {
	now := time.Now()
	for h, t := range m.tokens {
		if t.ExpiresAt.Before(now) {
			delete(m.tokens, h)
		}
	}
	return nil
}

type mockRefreshTokenRepo struct {
	tokens map[string]*models.RefreshToken
	// disabled stands in for users.disabled.
	disabled map[uuid.UUID]bool
}

func newMockRefreshTokenRepo() *mockRefreshTokenRepo {
	return &mockRefreshTokenRepo{
		tokens: make(map[string]*models.RefreshToken),
	}
}

func (m *mockRefreshTokenRepo) Create(ctx context.Context, token *models.RefreshToken) error {
	token.ID = uuid.New()
	token.CreatedAt = time.Now()
	token.UpdatedAt = time.Now()
	m.tokens[token.TokenHash] = token
	return nil
}

func (m *mockRefreshTokenRepo) GetByTokenHash(ctx context.Context, tokenHash string) (*models.RefreshToken, error) {
	token, exists := m.tokens[tokenHash]
	if !exists {
		return nil, repository.ErrNotFound
	}
	return token, nil
}

func (m *mockRefreshTokenRepo) CreateInLiveSession(ctx context.Context, token *models.RefreshToken) error {
	for _, existing := range m.tokens {
		if existing.UserID == token.UserID && existing.SessionID == token.SessionID && live(existing) {
			return m.Create(ctx, token)
		}
	}
	return repository.ErrNotFound
}

func (m *mockRefreshTokenRepo) RevokeAllForUser(ctx context.Context, userID uuid.UUID) error {
	for _, token := range m.tokens {
		if token.UserID == userID {
			revoke(token)
		}
	}
	return nil
}

func (m *mockRefreshTokenRepo) MarkRotated(ctx context.Context, tokenHash string) error {
	token, exists := m.tokens[tokenHash]
	if !exists {
		return repository.ErrNotFound
	}
	rotated := token.RotatedAt == nil
	revoke(token)
	if rotated {
		now := time.Now()
		token.RotatedAt = &now
	}
	return nil
}

// revoke marks a token revoked, stamping revoked_at on the first revocation.
func revoke(token *models.RefreshToken) {
	if token.Revoked {
		return
	}
	now := time.Now()
	token.Revoked = true
	token.RevokedAt = &now
}

// live reports whether a token still authorises a refresh.
func live(token *models.RefreshToken) bool {
	return !token.Revoked && token.ExpiresAt.After(time.Now())
}

func (m *mockRefreshTokenRepo) TouchSession(ctx context.Context, sessionID uuid.UUID, at time.Time) error {
	for _, token := range m.tokens {
		if token.SessionID == sessionID {
			token.LastUsedAt = at
		}
	}
	return nil
}

func (m *mockRefreshTokenRepo) ListSessions(ctx context.Context, userID uuid.UUID) ([]*models.Session, error) {
	bySession := map[uuid.UUID]*models.Session{}
	for _, token := range m.tokens {
		if token.UserID != userID || !live(token) {
			continue
		}
		s, ok := bySession[token.SessionID]
		if !ok {
			bySession[token.SessionID] = &models.Session{
				ID:          token.SessionID,
				DeviceLabel: token.DeviceLabel,
				IPAddress:   token.IPAddress,
				CreatedAt:   token.CreatedAt,
				LastUsedAt:  token.LastUsedAt,
				ExpiresAt:   token.ExpiresAt,
			}
			continue
		}
		if token.CreatedAt.Before(s.CreatedAt) {
			s.CreatedAt = token.CreatedAt
		}
		if token.LastUsedAt.After(s.LastUsedAt) {
			s.LastUsedAt = token.LastUsedAt
		}
		if token.ExpiresAt.After(s.ExpiresAt) {
			s.ExpiresAt = token.ExpiresAt
		}
	}

	sessions := make([]*models.Session, 0, len(bySession))
	for _, s := range bySession {
		sessions = append(sessions, s)
	}
	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].LastUsedAt.After(sessions[j].LastUsedAt)
	})
	return sessions, nil
}

func (m *mockRefreshTokenRepo) RevokeSession(ctx context.Context, userID, sessionID uuid.UUID) error {
	found := false
	for _, token := range m.tokens {
		if token.UserID == userID && token.SessionID == sessionID && !token.Revoked {
			revoke(token)
			found = true
		}
	}
	if !found {
		return repository.ErrNotFound
	}
	return nil
}

func (m *mockRefreshTokenRepo) RevokeSessionsExcept(ctx context.Context, userID, keep uuid.UUID) (int64, error) {
	revoked := map[uuid.UUID]bool{}
	for _, token := range m.tokens {
		if token.UserID == userID && token.SessionID != keep && !token.Revoked {
			revoke(token)
			revoked[token.SessionID] = true
		}
	}
	return int64(len(revoked)), nil
}

func (m *mockRefreshTokenRepo) EvictOldestSessions(ctx context.Context, userID uuid.UUID, keep int) (int64, error) {
	sessions, err := m.ListSessions(ctx, userID)
	if err != nil {
		return 0, err
	}
	if keep < 0 {
		keep = 0
	}
	if len(sessions) <= keep {
		return 0, nil
	}

	var evicted int64
	for _, s := range sessions[keep:] {
		if err := m.RevokeSession(ctx, userID, s.ID); err == nil {
			evicted++
		}
	}
	return evicted, nil
}

func (m *mockRefreshTokenRepo) AccessTokenState(_ context.Context, userID, sessionID uuid.UUID) (bool, bool, error) {
	for _, token := range m.tokens {
		if token.UserID == userID && token.SessionID == sessionID && live(token) {
			return m.disabled[userID], true, nil
		}
	}
	return m.disabled[userID], false, nil
}

func (m *mockRefreshTokenRepo) CountActiveSessions(ctx context.Context) (int64, error) {
	sessions := map[uuid.UUID]bool{}
	for _, token := range m.tokens {
		if live(token) {
			sessions[token.SessionID] = true
		}
	}
	return int64(len(sessions)), nil
}

func (m *mockRefreshTokenRepo) DeleteForUser(ctx context.Context, userID uuid.UUID) error {
	for hash, token := range m.tokens {
		if token.UserID == userID {
			delete(m.tokens, hash)
		}
	}
	return nil
}

func (m *mockRefreshTokenRepo) DeleteExpired(ctx context.Context) error {
	now := time.Now()
	for hash, token := range m.tokens {
		if token.ExpiresAt.Before(now) {
			delete(m.tokens, hash)
		}
	}
	return nil
}

type mockPasswordResetRepo struct {
	tokens map[string]*models.PasswordResetToken
}

func newMockPasswordResetRepo() *mockPasswordResetRepo {
	return &mockPasswordResetRepo{
		tokens: make(map[string]*models.PasswordResetToken),
	}
}

func (m *mockPasswordResetRepo) Create(ctx context.Context, token *models.PasswordResetToken) error {
	token.ID = uuid.New()
	token.CreatedAt = time.Now()
	m.tokens[token.TokenHash] = token
	return nil
}

func (m *mockPasswordResetRepo) GetByTokenHash(ctx context.Context, tokenHash string) (*models.PasswordResetToken, error) {
	token, exists := m.tokens[tokenHash]
	if !exists {
		return nil, repository.ErrNotFound
	}
	return token, nil
}

func (m *mockPasswordResetRepo) MarkAsUsed(ctx context.Context, tokenHash string) error {
	token, exists := m.tokens[tokenHash]
	if !exists {
		return repository.ErrNotFound
	}
	token.Used = true
	return nil
}

func (m *mockPasswordResetRepo) DeleteExpired(ctx context.Context) error {
	now := time.Now()
	for hash, token := range m.tokens {
		if token.ExpiresAt.Before(now) {
			delete(m.tokens, hash)
		}
	}
	return nil
}

func (m *mockPasswordResetRepo) DeleteForUser(ctx context.Context, userID uuid.UUID) error {
	for hash, token := range m.tokens {
		if token.UserID == userID {
			delete(m.tokens, hash)
		}
	}
	return nil
}

// Test functions
func setupAuthService() *service.AuthService {
	userRepo := newMockUserRepo()
	refreshTokenRepo := newMockRefreshTokenRepo()
	passwordResetRepo := newMockPasswordResetRepo()
	emailVerifyRepo := newMockEmailVerificationRepo()
	jwtManager := jwt.NewManager("test-secret", "test-refresh-secret", 15*time.Minute, 7*24*time.Hour)
	return service.NewAuthService(userRepo, refreshTokenRepo, passwordResetRepo, emailVerifyRepo, jwtManager,
		service.NewTwoFactorService(userRepo, jwtManager, nil), service.SessionPolicy{})
}

func TestRegister(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	input := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}

	user, verificationToken, err := authService.Register(ctx, input)
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	if user.Email != input.Email {
		t.Errorf("Expected email %s, got %s", input.Email, user.Email)
	}

	if verificationToken == "" {
		t.Error("Expected verification token to be generated")
	}
}

func TestRegisterPreferredLocale(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"explicit de", "de", "de"},
		{"explicit en", "en", "en"},
		{"omitted defaults to en", "", "en"},
		{"unknown defaults to en", "fr", "en"},
		{"normalized casing", "DE", "de"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			authService := setupAuthService()
			user, _, err := authService.Register(ctx, service.RegisterInput{
				Email:           "test@example.com",
				Password:        "Password1234!",
				Name:            "Test User",
				PreferredLocale: tt.input,
			})
			if err != nil {
				t.Fatalf("Register failed: %v", err)
			}
			if user.PreferredLocale != tt.want {
				t.Errorf("PreferredLocale = %q, want %q", user.PreferredLocale, tt.want)
			}
		})
	}
}

func TestRegisterDuplicateEmail(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	input := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}

	// First registration should succeed
	_, _, err := authService.Register(ctx, input)
	if err != nil {
		t.Fatalf("First registration failed: %v", err)
	}

	// Second registration with same email should fail
	_, _, err = authService.Register(ctx, input)
	if !errors.Is(err, service.ErrUserAlreadyExists) {
		t.Errorf("Expected ErrUserAlreadyExists, got %v", err)
	}
}

func TestMarkEmailVerified(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	user, _, err := authService.Register(ctx, service.RegisterInput{
		Email:    "mark-verified@example.com",
		Password: "Password1234!",
		Name:     "Mark Verified",
	})
	if err != nil {
		t.Fatalf("Registration failed: %v", err)
	}

	if user.EmailVerified {
		user.EmailVerified = false
	}

	if err := authService.MarkEmailVerified(ctx, user.ID); err != nil {
		t.Fatalf("MarkEmailVerified failed: %v", err)
	}

	updated, err := authService.GetUserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetUserByID failed: %v", err)
	}
	if !updated.EmailVerified {
		t.Error("Expected user to be verified after MarkEmailVerified")
	}
}

func TestLogin(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	registerInput := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}

	// Register user first
	_, _, err := authService.Register(ctx, registerInput)
	if err != nil {
		t.Fatalf("Registration failed: %v", err)
	}

	// Test login
	loginInput := service.LoginInput{
		Email:    "test@example.com",
		Password: "Password1234!",
	}

	user, tokens, err := authService.Login(ctx, loginInput)
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}

	if user.Email != loginInput.Email {
		t.Errorf("Expected email %s, got %s", loginInput.Email, user.Email)
	}

	if tokens.AccessToken == "" {
		t.Error("Expected access token to be generated")
	}
}

func TestLoginInvalidPassword(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	registerInput := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}

	// Register user first
	_, _, err := authService.Register(ctx, registerInput)
	if err != nil {
		t.Fatalf("Registration failed: %v", err)
	}

	// Test login with wrong password
	loginInput := service.LoginInput{
		Email:    "test@example.com",
		Password: "WrongPassword1!",
	}

	_, _, err = authService.Login(ctx, loginInput)
	if !errors.Is(err, service.ErrInvalidCredentials) {
		t.Errorf("Expected ErrInvalidCredentials, got %v", err)
	}
}

func TestPasswordHashing(t *testing.T) {
	password := "testpassword123"

	// Hash password
	hashed, err := hash.HashPassword(password)
	if err != nil {
		t.Fatalf("Failed to hash password: %v", err)
	}

	// Verify correct password
	err = hash.ComparePassword(hashed, password)
	if err != nil {
		t.Error("Failed to verify correct password")
	}

	// Verify incorrect password
	err = hash.ComparePassword(hashed, "WrongPassword1!")
	if err == nil {
		t.Error("Should have failed to verify incorrect password")
	}
}

func TestRefreshToken(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	registerInput := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}

	_, _, err := authService.Register(ctx, registerInput)
	if err != nil {
		t.Fatalf("Registration failed: %v", err)
	}

	_, tokens, err := authService.Login(ctx, service.LoginInput{Email: registerInput.Email, Password: registerInput.Password})
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}

	newTokens, err := authService.RefreshToken(ctx, tokens.RefreshToken)
	if err != nil {
		t.Fatalf("RefreshToken failed: %v", err)
	}

	if newTokens.AccessToken == "" || newTokens.RefreshToken == "" {
		t.Error("Expected new tokens")
	}
}

func TestRefreshTokenInvalid(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	_, err := authService.RefreshToken(ctx, "invalid-token")
	if !errors.Is(err, service.ErrInvalidToken) {
		t.Errorf("Expected ErrInvalidToken, got %v", err)
	}
}

func TestRefreshTokenRevoked(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	registerInput := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}

	_, _, err := authService.Register(ctx, registerInput)
	if err != nil {
		t.Fatalf("Registration failed: %v", err)
	}

	_, tokens, err := authService.Login(ctx, service.LoginInput{Email: registerInput.Email, Password: registerInput.Password})
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}

	if err := authService.Logout(ctx, tokens.RefreshToken); err != nil {
		t.Fatalf("Logout failed: %v", err)
	}

	_, err = authService.RefreshToken(ctx, tokens.RefreshToken)
	if !errors.Is(err, service.ErrTokenRevoked) {
		t.Errorf("Expected ErrTokenRevoked, got %v", err)
	}
}

func TestLogout(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	registerInput := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}

	_, _, err := authService.Register(ctx, registerInput)
	if err != nil {
		t.Fatalf("Registration failed: %v", err)
	}

	_, tokens, err := authService.Login(ctx, service.LoginInput{Email: registerInput.Email, Password: registerInput.Password})
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}

	err = authService.Logout(ctx, tokens.RefreshToken)
	if err != nil {
		t.Errorf("Logout failed: %v", err)
	}
}

func TestRequestPasswordReset(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	registerInput := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}

	_, _, err := authService.Register(ctx, registerInput)
	if err != nil {
		t.Fatalf("Registration failed: %v", err)
	}

	reset, err := authService.RequestPasswordReset(ctx, "test@example.com")
	if err != nil {
		t.Fatalf("RequestPasswordReset failed: %v", err)
	}

	if reset.Token == "" {
		t.Error("Expected reset token")
	}
	if reset.Email != "test@example.com" {
		t.Errorf("Expected Email = test@example.com, got %q", reset.Email)
	}
	if reset.Name != "Test User" {
		t.Errorf("Expected Name = Test User, got %q", reset.Name)
	}
	if reset.TwoFactorEnabled {
		t.Error("Expected TwoFactorEnabled = false for an account without 2FA")
	}
}

func TestRequestPasswordResetNonExistentUser(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	reset, err := authService.RequestPasswordReset(ctx, "nonexistent@example.com")
	if err != nil {
		t.Errorf("RequestPasswordReset should not error for non-existent user: %v", err)
	}

	if reset.Token != "" {
		t.Error("Should not return token for non-existent user")
	}
	if reset.Email != "" {
		t.Errorf("Should not return email for non-existent user, got %q", reset.Email)
	}
}

func TestResetPassword(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	registerInput := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}

	_, _, err := authService.Register(ctx, registerInput)
	if err != nil {
		t.Fatalf("Registration failed: %v", err)
	}

	reset, err := authService.RequestPasswordReset(ctx, "test@example.com")
	if err != nil {
		t.Fatalf("RequestPasswordReset failed: %v", err)
	}

	if _, err := authService.ResetPassword(ctx, reset.Token, "NewPassword456!", ""); err != nil {
		t.Fatalf("ResetPassword failed: %v", err)
	}

	loginInput := service.LoginInput{
		Email:    "test@example.com",
		Password: "NewPassword456!",
	}

	_, _, err = authService.Login(ctx, loginInput)
	if err != nil {
		t.Errorf("Login with new password failed: %v", err)
	}
}

func TestResetPasswordInvalidToken(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	_, err := authService.ResetPassword(ctx, "invalid-token", "newpassword", "")
	if !errors.Is(err, service.ErrInvalidToken) {
		t.Errorf("Expected ErrInvalidToken, got %v", err)
	}
}

func TestResetPasswordUsedToken(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	registerInput := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}

	_, _, err := authService.Register(ctx, registerInput)
	if err != nil {
		t.Fatalf("Registration failed: %v", err)
	}

	reset, err := authService.RequestPasswordReset(ctx, "test@example.com")
	if err != nil {
		t.Fatalf("RequestPasswordReset failed: %v", err)
	}

	if _, err := authService.ResetPassword(ctx, reset.Token, "NewPassword456!", ""); err != nil {
		t.Fatalf("ResetPassword failed: %v", err)
	}

	_, err = authService.ResetPassword(ctx, reset.Token, "anotherpassword", "")
	if !errors.Is(err, service.ErrTokenUsed) {
		t.Errorf("Expected ErrTokenUsed, got %v", err)
	}
}

func TestChangePassword(t *testing.T) {
	userRepo := newMockUserRepo()
	refreshTokenRepo := newMockRefreshTokenRepo()
	passwordResetRepo := newMockPasswordResetRepo()
	jwtManager := jwt.NewManager("test-secret", "test-refresh-secret", 15*time.Minute, 7*24*time.Hour)

	authService := service.NewAuthService(userRepo, refreshTokenRepo, passwordResetRepo, newMockEmailVerificationRepo(), jwtManager,
		service.NewTwoFactorService(userRepo, jwtManager, nil), service.SessionPolicy{})
	ctx := context.Background()

	// Register a user
	registerInput := service.RegisterInput{
		Email:    "change@example.com",
		Password: "OldPassword123!",
		Name:     "Change Test",
	}
	_, _, err := authService.Register(ctx, registerInput)
	if err != nil {
		t.Fatalf("Registration failed: %v", err)
	}

	// Get user to find ID
	user, _ := userRepo.GetByEmail(ctx, "change@example.com")

	// Change password with correct current password
	err = authService.ChangePassword(ctx, user.ID, "OldPassword123!", "NewPassword456!")
	if err != nil {
		t.Fatalf("ChangePassword failed: %v", err)
	}

	// Verify new password works
	err = hash.ComparePassword(user.PasswordHash, "NewPassword456!")
	if err != nil {
		t.Error("New password doesn't match after change")
	}

	// Change password with wrong current password should fail
	err = authService.ChangePassword(ctx, user.ID, "WrongPassword1!", "another123")
	if !errors.Is(err, service.ErrInvalidCredentials) {
		t.Errorf("Expected ErrInvalidCredentials, got %v", err)
	}

	// Change to short password should fail
	err = authService.ChangePassword(ctx, user.ID, "NewPassword456!", "short")
	if err == nil {
		t.Error("Expected error for short password, got nil")
	}
}

func TestDeleteUser(t *testing.T) {
	userRepo := newMockUserRepo()
	refreshTokenRepo := newMockRefreshTokenRepo()
	passwordResetRepo := newMockPasswordResetRepo()
	jwtManager := jwt.NewManager("test-secret", "test-refresh-secret", 15*time.Minute, 7*24*time.Hour)

	authService := service.NewAuthService(userRepo, refreshTokenRepo, passwordResetRepo, newMockEmailVerificationRepo(), jwtManager,
		service.NewTwoFactorService(userRepo, jwtManager, nil), service.SessionPolicy{})
	ctx := context.Background()

	// Register a user
	registerInput := service.RegisterInput{
		Email:    "delete@example.com",
		Password: "Password1234!",
		Name:     "Delete Test",
	}
	_, _, err := authService.Register(ctx, registerInput)
	if err != nil {
		t.Fatalf("Registration failed: %v", err)
	}

	user, _ := userRepo.GetByEmail(ctx, "delete@example.com")
	userID := user.ID

	// Delete with wrong password should fail
	err = authService.DeleteUser(ctx, userID, "WrongPassword1!")
	if !errors.Is(err, service.ErrInvalidCredentials) {
		t.Errorf("Expected ErrInvalidCredentials, got %v", err)
	}

	// Delete with correct password should succeed
	err = authService.DeleteUser(ctx, userID, "Password1234!")
	if err != nil {
		t.Fatalf("DeleteUser failed: %v", err)
	}

	// Verify user is gone
	_, err = authService.GetUserByID(ctx, userID)
	if err == nil {
		t.Error("Expected error when getting deleted user, got nil")
	}
}

func TestRegister_EmptyEmail(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	input := service.RegisterInput{
		Email:    "",
		Password: "Password1234!",
		Name:     "Test User",
	}
	_, _, err := authService.Register(ctx, input)
	if !errors.Is(err, service.ErrEmailRequired) {
		t.Errorf("Expected ErrEmailRequired, got %v", err)
	}
}

func TestRegister_EmptyPassword(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	input := service.RegisterInput{
		Email:    "test@example.com",
		Password: "",
		Name:     "Test User",
	}
	_, _, err := authService.Register(ctx, input)
	if !errors.Is(err, service.ErrPasswordRequired) {
		t.Errorf("Expected ErrPasswordRequired, got %v", err)
	}
}

func TestRegister_EmptyName(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	input := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "",
	}
	_, _, err := authService.Register(ctx, input)
	if !errors.Is(err, service.ErrNameRequired) {
		t.Errorf("Expected ErrNameRequired, got %v", err)
	}
}

func TestRegister_ShortPassword(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	input := service.RegisterInput{
		Email:    "test@example.com",
		Password: "short",
		Name:     "Test User",
	}
	_, _, err := authService.Register(ctx, input)
	if !errors.Is(err, service.ErrPasswordTooShort) {
		t.Errorf("Expected ErrPasswordTooShort, got %v", err)
	}
}

// Registration runs the full password policy, not just the length check — a
// long password missing a character class is rejected too.
func TestRegister_WeakPassword(t *testing.T) {
	cases := map[string]string{
		"no lowercase": "ABCDEFGHIJ1!",
		"no uppercase": "abcdefghij1!",
		"no digit":     "Abcdefghijk!",
		"no special":   "Abcdefghij12",
	}

	for name, password := range cases {
		t.Run(name, func(t *testing.T) {
			authService := setupAuthService()
			ctx := context.Background()

			_, _, err := authService.Register(ctx, service.RegisterInput{
				Email:    "test@example.com",
				Password: password,
				Name:     "Test User",
			})
			if !errors.Is(err, service.ErrPasswordTooWeak) {
				t.Errorf("Register(%q) = %v, want ErrPasswordTooWeak", password, err)
			}
		})
	}
}

func TestRegister_InvalidEmail(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	input := service.RegisterInput{
		Email:    "not-an-email",
		Password: "Password1234!",
		Name:     "Test User",
	}
	_, _, err := authService.Register(ctx, input)
	if !errors.Is(err, service.ErrInvalidEmail) {
		t.Errorf("Expected ErrInvalidEmail, got %v", err)
	}
}

func TestLogin_NonexistentUser(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	loginInput := service.LoginInput{
		Email:    "nobody@example.com",
		Password: "Password1234!",
	}
	_, _, err := authService.Login(ctx, loginInput)
	if !errors.Is(err, service.ErrInvalidCredentials) {
		t.Errorf("Expected ErrInvalidCredentials, got %v", err)
	}
}

func TestGetUserByID(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	input := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}
	user, _, _ := authService.Register(ctx, input)

	got, err := authService.GetUserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetUserByID() error = %v", err)
	}
	if got.Email != "test@example.com" {
		t.Errorf("Email = %q, want test@example.com", got.Email)
	}
}

func TestGetUserByID_NotFound(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	_, err := authService.GetUserByID(ctx, uuid.New())
	if err == nil {
		t.Error("Expected error for non-existent user")
	}
}

func TestUpdateUser(t *testing.T) {
	userRepo := newMockUserRepo()
	refreshTokenRepo := newMockRefreshTokenRepo()
	passwordResetRepo := newMockPasswordResetRepo()
	jwtManager := jwt.NewManager("test-secret", "test-refresh-secret", 15*time.Minute, 7*24*time.Hour)
	authService := service.NewAuthService(userRepo, refreshTokenRepo, passwordResetRepo, newMockEmailVerificationRepo(), jwtManager,
		service.NewTwoFactorService(userRepo, jwtManager, nil), service.SessionPolicy{})
	ctx := context.Background()

	input := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}
	user, _, _ := authService.Register(ctx, input)

	user.Name = "Updated Name"
	err := authService.UpdateUser(ctx, user)
	if err != nil {
		t.Fatalf("UpdateUser() error = %v", err)
	}

	got, _ := authService.GetUserByID(ctx, user.ID)
	if got.Name != "Updated Name" {
		t.Errorf("Name = %q, want Updated Name", got.Name)
	}
}

func TestGenerateTokensForUser(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	input := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}
	user, _, _ := authService.Register(ctx, input)

	tokens, err := authService.GenerateTokensForUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("GenerateTokensForUser() error = %v", err)
	}
	if tokens.AccessToken == "" {
		t.Error("Expected non-empty access token")
	}
	if tokens.RefreshToken == "" {
		t.Error("Expected non-empty refresh token")
	}
}

func TestRegister_LongPassword(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	longPassword := make([]byte, 73)
	for i := range longPassword {
		longPassword[i] = 'a'
	}
	input := service.RegisterInput{
		Email:    "test@example.com",
		Password: string(longPassword),
		Name:     "Test User",
	}
	_, _, err := authService.Register(ctx, input)
	if !errors.Is(err, service.ErrPasswordTooLong) {
		t.Errorf("Expected ErrPasswordTooLong, got %v", err)
	}
}

func TestRegister_EmailNormalization(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	input := service.RegisterInput{
		Email:    "  Test@Example.COM  ",
		Password: "Password1234!",
		Name:     "Test User",
	}
	user, _, err := authService.Register(ctx, input)
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	if user.Email != "test@example.com" {
		t.Errorf("Email = %q, want 'test@example.com' (normalized)", user.Email)
	}
}

func TestLogin_EmailNormalization(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	input := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}
	_, _, _ = authService.Register(ctx, input)

	// Login with different casing should work
	loginInput := service.LoginInput{
		Email:    "  TEST@EXAMPLE.COM  ",
		Password: "Password1234!",
	}
	user, _, err := authService.Login(ctx, loginInput)
	if err != nil {
		t.Fatalf("Login with different case failed: %v", err)
	}
	if user.Email != "test@example.com" {
		t.Errorf("Email = %q, want test@example.com", user.Email)
	}
}

func TestResetPassword_ShortPassword(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	input := service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	}
	_, _, _ = authService.Register(ctx, input)

	reset, _ := authService.RequestPasswordReset(ctx, "test@example.com")

	_, err := authService.ResetPassword(ctx, reset.Token, "short", "")
	if !errors.Is(err, service.ErrPasswordTooShort) {
		t.Errorf("Expected ErrPasswordTooShort, got %v", err)
	}
}

// A reset cannot be used to slip a policy-violating password past the rules
// that registration enforces.
func TestResetPassword_WeakPassword(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	_, _, _ = authService.Register(ctx, service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	})
	reset, _ := authService.RequestPasswordReset(ctx, "test@example.com")

	// Long enough, but no special character.
	_, err := authService.ResetPassword(ctx, reset.Token, "Abcdefghij12", "")
	if !errors.Is(err, service.ErrPasswordTooWeak) {
		t.Errorf("ResetPassword with weak password = %v, want ErrPasswordTooWeak", err)
	}
}

// Neither can a change-password call.
func TestChangePassword_WeakPassword(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	user, _, _ := authService.Register(ctx, service.RegisterInput{
		Email:    "test@example.com",
		Password: "Password1234!",
		Name:     "Test User",
	})

	err := authService.ChangePassword(ctx, user.ID, "Password1234!", "Abcdefghij12")
	if !errors.Is(err, service.ErrPasswordTooWeak) {
		t.Errorf("ChangePassword with weak password = %v, want ErrPasswordTooWeak", err)
	}

	// The upper length bound applies to ChangePassword too.
	long := strings.Repeat("aB1!", 18) + "x"
	if err := authService.ChangePassword(ctx, user.ID, "Password1234!", long); !errors.Is(err, service.ErrPasswordTooLong) {
		t.Errorf("ChangePassword with %d-byte password = %v, want ErrPasswordTooLong", len(long), err)
	}
}

// Verifying the email marks the address verified and starts no session.
func TestVerifyEmailStartsNoSession(t *testing.T) {
	userRepo := newMockUserRepo()
	refreshTokenRepo := newMockRefreshTokenRepo()
	jwtManager := jwt.NewManager("test-secret", "test-refresh-secret", 15*time.Minute, 7*24*time.Hour)
	authService := service.NewAuthService(userRepo, refreshTokenRepo, newMockPasswordResetRepo(),
		newMockEmailVerificationRepo(), jwtManager, service.NewTwoFactorService(userRepo, jwtManager, nil),
		service.SessionPolicy{})
	ctx := context.Background()

	user, verificationToken, err := authService.Register(ctx, service.RegisterInput{
		Email:    "verify-nosession@example.com",
		Password: "Password1234!",
		Name:     "Verify No Session",
	})
	if err != nil {
		t.Fatalf("Registration failed: %v", err)
	}
	user.EmailVerified = false
	user.LastLoginAt = nil

	verified, err := authService.VerifyEmail(ctx, verificationToken)
	if err != nil {
		t.Fatalf("VerifyEmail failed: %v", err)
	}
	if !verified.EmailVerified {
		t.Error("VerifyEmail did not mark the address verified")
	}
	if verified.LastLoginAt != nil {
		t.Error("VerifyEmail recorded a login")
	}
	if n := len(refreshTokenRepo.tokens); n != 0 {
		t.Errorf("VerifyEmail created %d refresh tokens, want 0", n)
	}
}

func TestLoginRecordsLastLogin(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	if _, _, err := authService.Register(ctx, service.RegisterInput{
		Email:    "login-stamp@example.com",
		Password: "Password1234!",
		Name:     "Login Stamp",
	}); err != nil {
		t.Fatalf("Registration failed: %v", err)
	}

	user, _, err := authService.Login(ctx, service.LoginInput{
		Email:    "login-stamp@example.com",
		Password: "Password1234!",
	})
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}
	if user.LastLoginAt == nil {
		t.Fatal("Login did not record a last login")
	}

	stored, err := authService.GetUserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetUserByID failed: %v", err)
	}
	if stored.LastLoginAt == nil {
		t.Error("Login did not persist the last login")
	}
}

// RecordActivity writes at most once per ActivityGranularity per account.
func TestRecordActivityThrottlesWrites(t *testing.T) {
	userRepo := newMockUserRepo()
	jwtManager := jwt.NewManager("test-secret", "test-refresh-secret", 15*time.Minute, 7*24*time.Hour)
	authService := service.NewAuthService(userRepo, newMockRefreshTokenRepo(), newMockPasswordResetRepo(),
		newMockEmailVerificationRepo(), jwtManager, service.NewTwoFactorService(userRepo, jwtManager, nil),
		service.SessionPolicy{})
	ctx := context.Background()

	alice, bob := uuid.New(), uuid.New()
	authService.RecordActivity(ctx, alice)
	authService.RecordActivity(ctx, alice)
	authService.RecordActivity(ctx, bob)

	if len(userRepo.touches) != 2 {
		t.Fatalf("expected 2 writes (one per account), got %d", len(userRepo.touches))
	}
	if userRepo.touches[0] != alice || userRepo.touches[1] != bob {
		t.Errorf("unexpected write order: %v", userRepo.touches)
	}
}

// A login stamps activity, so a request right after it writes nothing more.
func TestRecordActivitySkippedRightAfterLogin(t *testing.T) {
	userRepo := newMockUserRepo()
	jwtManager := jwt.NewManager("test-secret", "test-refresh-secret", 15*time.Minute, 7*24*time.Hour)
	authService := service.NewAuthService(userRepo, newMockRefreshTokenRepo(), newMockPasswordResetRepo(),
		newMockEmailVerificationRepo(), jwtManager, service.NewTwoFactorService(userRepo, jwtManager, nil),
		service.SessionPolicy{})
	ctx := context.Background()

	if _, _, err := authService.Register(ctx, service.RegisterInput{
		Email: "activity@example.com", Password: "Password1234!", Name: "Activity",
	}); err != nil {
		t.Fatalf("Registration failed: %v", err)
	}
	user, _, err := authService.Login(ctx, service.LoginInput{Email: "activity@example.com", Password: "Password1234!"})
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}

	authService.RecordActivity(ctx, user.ID)
	if len(userRepo.touches) != 0 {
		t.Errorf("expected no activity write right after login, got %d", len(userRepo.touches))
	}
}

// A password-only login on a 2FA account does not stamp LastLoginAt.
func TestLoginWithTwoFactorDefersLastLogin(t *testing.T) {
	authService := setupAuthService()
	ctx := context.Background()

	user, _, err := authService.Register(ctx, service.RegisterInput{
		Email:    "2fa-stamp@example.com",
		Password: "Password1234!",
		Name:     "TwoFactor Stamp",
	})
	if err != nil {
		t.Fatalf("Registration failed: %v", err)
	}
	secret := "SECRET"
	user.TwoFactorEnabled = true
	user.TwoFactorSecret = &secret

	loggedIn, _, err := authService.Login(ctx, service.LoginInput{
		Email:    "2fa-stamp@example.com",
		Password: "Password1234!",
	})
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}
	if loggedIn.LastLoginAt != nil {
		t.Error("Login recorded a last login before the second factor was verified")
	}
}

// ConsumeRecoveryCode mirrors the atomic DB behaviour: it removes the hash and
// reports whether THIS call was the one that removed it.
func (m *mockUserRepo) ConsumeRecoveryCode(_ context.Context, id uuid.UUID, codeHash string) (bool, error) {
	for _, u := range m.users {
		if u.ID != id {
			continue
		}
		for i, h := range u.RecoveryCodes {
			if h == codeHash {
				u.RecoveryCodes = append(u.RecoveryCodes[:i], u.RecoveryCodes[i+1:]...)
				return true, nil
			}
		}
	}
	return false, nil
}
