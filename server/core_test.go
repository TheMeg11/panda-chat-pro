package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
	"time"
)

func testConfig() {
	cfg = &Config{AppSecret: "unit-test-secret-0123456789", FileTTLHours: 24}
	cfg.BackupKey = deriveKey(cfg.AppSecret, "panda-chat:backup:v1")
}

func TestPasswordHashRoundTrip(t *testing.T) {
	h := hashPassword("correct horse")
	if !verifyPassword("correct horse", h) {
		t.Fatal("valid password rejected")
	}
	if verifyPassword("wrong", h) {
		t.Fatal("wrong password accepted")
	}
	if verifyPassword("x", "bcrypt$whatever") {
		t.Fatal("foreign hash format accepted")
	}
}

// A hash produced by v2.x (Node scrypt, same parameters) must keep working after the migration.
func TestPasswordHashFromV2(t *testing.T) {
	const v2 = "scrypt$16384$8$1$AAECAwQFBgcICQoLDA0ODw==$" // salt 0..15, key filled below
	// Regenerate with the Go implementation using the fixed salt, then verify the parser path.
	key, err := scryptLimited("password123", []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}, 16384, 8, 1, 64)
	if err != nil {
		t.Fatal(err)
	}
	stored := v2 + base64.StdEncoding.EncodeToString(key)
	if !verifyPassword("password123", stored) {
		t.Fatal("v2-format hash rejected")
	}
}

func TestHotpRFC4226(t *testing.T) {
	secret := []byte("12345678901234567890")
	want := []string{"755224", "287082", "359152", "969429", "338314"}
	for i, w := range want {
		if got := hotp(secret, uint64(i)); got != w {
			t.Fatalf("hotp(%d)=%s want %s", i, got, w)
		}
	}
}

func TestVerifyTotpWindow(t *testing.T) {
	secret := generateTotpSecret()
	raw, _ := b32.DecodeString(secret)
	now := time.Unix(1_800_000_000, 0)
	step := now.Unix() / 30
	if got := verifyTotp(secret, hotp(raw, uint64(step-1)), 1, now); got != step-1 {
		t.Fatalf("previous step not accepted: %d", got)
	}
	if got := verifyTotp(secret, hotp(raw, uint64(step+3)), 1, now); got != -1 {
		t.Fatal("code outside the window accepted")
	}
	if verifyTotp(secret, "12345", 1, now) != -1 {
		t.Fatal("malformed code accepted")
	}
}

func TestSecretBoxRoundTrip(t *testing.T) {
	testConfig()
	enc := encryptSecret("JBSWY3DPEHPK3PXP")
	got, err := decryptSecret(enc)
	if err != nil || got != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("round trip failed: %q %v", got, err)
	}
	if _, err := decryptSecret(enc[:len(enc)-4] + "AAAA"); err == nil {
		t.Fatal("tampered ciphertext decrypted")
	}
}

func TestBackupEnvelope(t *testing.T) {
	testConfig()
	sealed, err := sealBackup([]byte("archive bytes"))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := openBackup(sealed)
	if err != nil || string(plain) != "archive bytes" {
		t.Fatalf("open failed: %q %v", plain, err)
	}
	cfg.BackupKey = deriveKey("another secret", "panda-chat:backup:v1")
	if _, err := openBackup(sealed); err == nil {
		t.Fatal("opened with the wrong key")
	}
}

func TestV2Helpers(t *testing.T) {
	if got := v2ms("2026-01-02T03:04:05.678Z"); got != int64(1767323045678) {
		t.Fatalf("iso → ms: %v", got)
	}
	if v2ms(nil) != nil || v2ms("garbage") != nil {
		t.Fatal("nil/garbage timestamps must stay NULL")
	}
	if v2bool(true) != 1 || v2bool(nil) != 0 {
		t.Fatal("bool conversion")
	}
	if !looksLikeJSON([]byte("  \n{\"app\":1}")) || looksLikeJSON([]byte("panda.db\x00\x00")) {
		t.Fatal("archive sniffing")
	}
}

func encodePNG(t *testing.T, w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 7), uint8(y * 3), uint8(x ^ y), 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestNormalizeAvatarCropsAndShrinks(t *testing.T) {
	out, err := normalizeAvatar(encodePNG(t, 900, 600))
	if err != nil {
		t.Fatal(err)
	}
	c, err := jpeg.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("output is not JPEG: %v", err)
	}
	if c.Width != avatarSide || c.Height != avatarSide {
		t.Fatalf("got %dx%d, want %dx%d", c.Width, c.Height, avatarSide, avatarSide)
	}
	if len(out) > 60<<10 {
		t.Fatalf("avatar too large: %d bytes", len(out))
	}
}

func TestNormalizeAvatarKeepsSmallSquares(t *testing.T) {
	in := encodePNG(t, 128, 128)
	out, err := normalizeAvatar(in)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(in, out) {
		t.Fatal("an already-small square avatar should be stored untouched")
	}
}

func TestNormalizeAvatarRejectsGarbage(t *testing.T) {
	if _, err := normalizeAvatar([]byte("<svg onload=alert(1)>")); err == nil {
		t.Fatal("non-image accepted")
	}
}

func TestNormalizeAvatarRejectsDots(t *testing.T) {
	if _, err := normalizeAvatar(encodePNG(t, 16, 16)); !errors.Is(err, errAvatarTooSmall) {
		t.Fatalf("16x16 avatar: want errAvatarTooSmall, got %v", err)
	}
	if _, err := normalizeAvatar(encodePNG(t, 100, 100)); err != nil {
		t.Fatalf("100x100 avatar must stay accepted (no 512 px floor): %v", err)
	}
}
