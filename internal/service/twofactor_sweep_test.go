package service_test

import (
	"bytes"
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/repository"
	"github.com/fjaeckel/ninerlog-api/internal/service"
	"github.com/fjaeckel/ninerlog-api/pkg/jwt"
	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"
)

// fakeSecretStore serves TwoFactorSecretRepository from a mock2FAUserRepo.
type fakeSecretStore struct {
	repo *mock2FAUserRepo
	// beforeReplace runs ahead of each Replace.
	beforeReplace func(userID uuid.UUID)
}

func (f *fakeSecretStore) ListWithoutPrefix(_ context.Context, prefix string, afterID uuid.UUID, limit int) ([]repository.StoredTwoFactorSecret, error) {
	var out []repository.StoredTwoFactorSecret
	for id, u := range f.repo.users {
		if u.TwoFactorSecret == nil || strings.HasPrefix(*u.TwoFactorSecret, prefix) {
			continue
		}
		if bytes.Compare(id[:], afterID[:]) <= 0 {
			continue
		}
		out = append(out, repository.StoredTwoFactorSecret{UserID: id, Secret: *u.TwoFactorSecret})
	}
	sort.Slice(out, func(i, j int) bool { return bytes.Compare(out[i].UserID[:], out[j].UserID[:]) < 0 })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeSecretStore) CountWithoutPrefix(ctx context.Context, prefix string) (int, error) {
	rows, err := f.ListWithoutPrefix(ctx, prefix, uuid.Nil, 1<<30)
	return len(rows), err
}

func (f *fakeSecretStore) CountWithPrefix(_ context.Context, prefix string) (int, error) {
	n := 0
	for _, u := range f.repo.users {
		if u.TwoFactorSecret != nil && strings.HasPrefix(*u.TwoFactorSecret, prefix) {
			n++
		}
	}
	return n, nil
}

func (f *fakeSecretStore) Replace(_ context.Context, userID uuid.UUID, current, next string) (bool, error) {
	if f.beforeReplace != nil {
		f.beforeReplace(userID)
	}
	u, ok := f.repo.users[userID]
	if !ok || u.TwoFactorSecret == nil || *u.TwoFactorSecret != current {
		return false, nil
	}
	u.TwoFactorSecret = &next
	return true, nil
}

func enrolPlaintext(t *testing.T, repo *mock2FAUserRepo) (uuid.UUID, string) {
	t.Helper()
	user := createTestUserFor2FA(repo)
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "NinerLog", AccountName: user.Email})
	if err != nil {
		t.Fatalf("generate totp: %v", err)
	}
	plain := key.Secret()
	user.TwoFactorEnabled = true
	user.TwoFactorSecret = &plain
	repo.users[user.ID] = user
	return user.ID, plain
}

func TestEncryptPlaintextSecrets_KeepsExistingCodesValid(t *testing.T) {
	svc, repo := setup2FAServiceEncrypted(t)
	store := &fakeSecretStore{repo: repo}
	svc.SetSecretStore(store)
	ctx := context.Background()

	seeds := map[uuid.UUID]string{}
	for i := 0; i < 3; i++ {
		id, seed := enrolPlaintext(t, repo)
		seeds[id] = seed
	}

	n, err := svc.EncryptPlaintextSecrets(ctx)
	if err != nil {
		t.Fatalf("EncryptPlaintextSecrets: %v", err)
	}
	if n != len(seeds) {
		t.Errorf("rewrote %d secrets, want %d", n, len(seeds))
	}

	for id, seed := range seeds {
		stored := *repo.users[id].TwoFactorSecret
		if !strings.HasPrefix(stored, "enc:v1:") || strings.Contains(stored, seed) {
			t.Errorf("secret for %s is not encrypted: %q", id, stored)
		}
		code, _ := totp.GenerateCode(seed, time.Now())
		valid, err := svc.ValidateTOTP(ctx, id, code)
		if err != nil || !valid {
			t.Errorf("code from the enrolled seed rejected after encryption: valid=%v err=%v", valid, err)
		}
	}

	remaining, err := svc.CountPlaintextSecrets(ctx)
	if err != nil || remaining != 0 {
		t.Errorf("CountPlaintextSecrets = %d, %v; want 0", remaining, err)
	}
	again, err := svc.EncryptPlaintextSecrets(ctx)
	if err != nil || again != 0 {
		t.Errorf("second run rewrote %d, %v; want 0", again, err)
	}
}

func TestEncryptPlaintextSecrets_LeavesConcurrentChange(t *testing.T) {
	svc, repo := setup2FAServiceEncrypted(t)
	ctx := context.Background()
	id, _ := enrolPlaintext(t, repo)

	changed := "NEWSECRETWRITTENMEANWHILE234567A"
	svc.SetSecretStore(&fakeSecretStore{repo: repo, beforeReplace: func(uid uuid.UUID) {
		if uid == id {
			repo.users[id].TwoFactorSecret = &changed
		}
	}})

	n, err := svc.EncryptPlaintextSecrets(ctx)
	if err != nil {
		t.Fatalf("EncryptPlaintextSecrets: %v", err)
	}
	if n != 0 {
		t.Errorf("rewrote %d secrets, want 0", n)
	}
	if got := *repo.users[id].TwoFactorSecret; got != changed {
		t.Errorf("concurrently written secret overwritten: %q", got)
	}
}

func TestEncryptPlaintextSecrets_NoKeyChangesNothing(t *testing.T) {
	repo := newMock2FAUserRepo()
	jwtMgr := jwt.NewManager("test-access-secret", "test-refresh-secret", 15*time.Minute, 7*24*time.Hour)
	svc := service.NewTwoFactorService(repo, jwtMgr, nil)
	svc.SetSecretStore(&fakeSecretStore{repo: repo})
	id, seed := enrolPlaintext(t, repo)

	n, err := svc.EncryptPlaintextSecrets(context.Background())
	if err != nil || n != 0 {
		t.Fatalf("EncryptPlaintextSecrets = %d, %v; want 0, nil", n, err)
	}
	if got := *repo.users[id].TwoFactorSecret; got != seed {
		t.Errorf("secret changed without a key: %q", got)
	}
	if svc.EncryptsSecrets() {
		t.Error("EncryptsSecrets() = true without a key")
	}
	if c, _ := svc.CountPlaintextSecrets(context.Background()); c != 1 {
		t.Errorf("CountPlaintextSecrets = %d, want 1", c)
	}
}

func TestEncryptPlaintextSecrets_WithoutStore(t *testing.T) {
	svc, _ := setup2FAServiceEncrypted(t)
	if _, err := svc.EncryptPlaintextSecrets(context.Background()); !errors.Is(err, service.ErrNoSecretStore) {
		t.Errorf("err = %v, want ErrNoSecretStore", err)
	}
}

func TestCheckSecretsReadable(t *testing.T) {
	ctx := context.Background()
	jwtMgr := jwt.NewManager("test-access-secret", "test-refresh-secret", 15*time.Minute, 7*24*time.Hour)

	// Secrets encrypted by a keyed service, then read by one without a key.
	keyed, repo := setup2FAServiceEncrypted(t)
	keyed.SetSecretStore(&fakeSecretStore{repo: repo})
	enrolPlaintext(t, repo)
	enrolPlaintext(t, repo)
	if _, err := keyed.EncryptPlaintextSecrets(ctx); err != nil {
		t.Fatalf("EncryptPlaintextSecrets: %v", err)
	}
	if err := keyed.CheckSecretsReadable(ctx); err != nil {
		t.Errorf("with the key: err = %v, want nil", err)
	}

	unkeyed := service.NewTwoFactorService(repo, jwtMgr, nil)
	unkeyed.SetSecretStore(&fakeSecretStore{repo: repo})
	err := unkeyed.CheckSecretsReadable(ctx)
	if !errors.Is(err, service.ErrUnreadableSecrets) {
		t.Fatalf("without the key: err = %v, want ErrUnreadableSecrets", err)
	}
	if !strings.Contains(err.Error(), "2 stored") {
		t.Errorf("error does not carry the count: %v", err)
	}

	// Plaintext only: nothing to lose without a key.
	plainRepo := newMock2FAUserRepo()
	plain := service.NewTwoFactorService(plainRepo, jwtMgr, nil)
	plain.SetSecretStore(&fakeSecretStore{repo: plainRepo})
	enrolPlaintext(t, plainRepo)
	if err := plain.CheckSecretsReadable(ctx); err != nil {
		t.Errorf("plaintext only: err = %v, want nil", err)
	}
}
