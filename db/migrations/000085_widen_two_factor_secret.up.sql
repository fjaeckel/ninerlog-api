-- users.two_factor_secret holds either a plaintext base32 TOTP secret (32 chars)
-- or, with TOTP_ENCRYPTION_KEY set, an "enc:v1:" + base64(nonce || ciphertext)
-- blob of 87 chars. VARCHAR(64) cannot hold the encrypted form.
ALTER TABLE users ALTER COLUMN two_factor_secret TYPE TEXT;

COMMENT ON COLUMN users.two_factor_secret IS
    'TOTP secret: "enc:v1:" AES-256-GCM blob when TOTP_ENCRYPTION_KEY is set, legacy base32 plaintext otherwise';
