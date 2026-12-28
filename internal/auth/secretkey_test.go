package auth

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testSecretKey(t *testing.T, fill byte) *SecretKey {
	t.Helper()
	k, err := ParseSecretKey([]byte(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{fill}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpen(t *testing.T) {
	k := testSecretKey(t, 1)
	plain, ad := []byte("top secret"), []byte("user-1")
	sealed := k.Seal(plain, ad)
	if sealed[0] != 0x01 {
		t.Errorf("version byte = %#x, want 0x01", sealed[0])
	}
	// version, nonce, ciphertext, GCM tag
	if got, want := len(sealed), 1+12+len(plain)+16; got != want {
		t.Errorf("len = %d, want %d", got, want)
	}
	got, err := k.Open(sealed, ad)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("Open = %q, %v", got, err)
	}
	if bytes.Equal(sealed, k.Seal(plain, ad)) {
		t.Error("two seals of the same plaintext are equal")
	}

	wrongVersion := bytes.Clone(sealed)
	wrongVersion[0] = 0x02
	for name, tc := range map[string]struct {
		key    *SecretKey
		sealed []byte
		ad     []byte
	}{
		"other ad":      {k, sealed, []byte("user-2")},
		"other key":     {testSecretKey(t, 2), sealed, ad},
		"other version": {k, wrongVersion, ad},
		"truncated":     {k, sealed[:10], ad},
		"empty":         {k, nil, ad},
	} {
		if _, err := tc.key.Open(tc.sealed, tc.ad); !errors.Is(err, ErrSealedInvalid) {
			t.Errorf("%s: err = %v, want ErrSealedInvalid", name, err)
		}
	}
}

func TestParseSecretKey(t *testing.T) {
	good := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	for _, in := range []string{good, good + "\n", good + "\r\n"} {
		if _, err := ParseSecretKey([]byte(in)); err != nil {
			t.Errorf("ParseSecretKey(%q): %v", in, err)
		}
	}
	for name, in := range map[string]string{
		"31 bytes":   base64.StdEncoding.EncodeToString(make([]byte, 31)),
		"33 bytes":   base64.StdEncoding.EncodeToString(make([]byte, 33)),
		"not base64": "not base64!",
		"empty":      "",
	} {
		_, err := ParseSecretKey([]byte(in))
		if err == nil || !strings.Contains(err.Error(), "SECRET_KEY_FILE") {
			t.Errorf("%s: err = %v, want one mentioning SECRET_KEY_FILE", name, err)
		}
	}
}

func TestReadSecretKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "key")
	enc := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	if err := os.WriteFile(path, []byte(enc+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	k, err := ReadSecretKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testSecretKey(t, 1).Open(k.Seal([]byte("x"), nil), nil); err != nil {
		t.Errorf("key read from file differs from the parsed one: %v", err)
	}
	_, err = ReadSecretKey(filepath.Join(dir, "missing"))
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "SECRET_KEY_FILE") {
		t.Errorf("missing file: err = %v", err)
	}
}

func TestMACStable(t *testing.T) {
	k, data := testSecretKey(t, 1), []byte("ABCDEFGHJK")
	mac := k.MAC(data)
	if !bytes.Equal(mac, k.MAC(data)) {
		t.Error("MAC is not stable")
	}
	if !bytes.Equal(mac, testSecretKey(t, 1).MAC(data)) {
		t.Error("MAC differs between two instances of one key")
	}
	if bytes.Equal(mac, testSecretKey(t, 2).MAC(data)) {
		t.Error("MAC is the same under another key")
	}
	if sum := sha256.Sum256(data); bytes.Equal(mac, sum[:]) {
		t.Error("MAC is a plain SHA-256")
	}
}

// Values made with a fixed key: they fail when the key derivation or the sealed
// format changes, which would make stored secrets and codes unreadable.
func TestSecretKeyKnownAnswers(t *testing.T) {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i)
	}
	k, err := ParseSecretKey([]byte(base64.StdEncoding.EncodeToString(raw)))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := hex.DecodeString("011b3adaba3661df24575b9db8b2d46083087393caab52af572a134ef0f24fcde994de55815543e3267cccfb9a")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := k.Open(sealed, []byte("user-1")); err != nil || string(got) != "JBSWY3DPEHPK3PXP" {
		t.Errorf("Open = %q, %v", got, err)
	}
	const mac = "0e31f90caad5b7278856632d2f88fabd46d2751cbeb90e5cac5b6c27e17ceef0"
	if got := hex.EncodeToString(k.MAC([]byte("ABCDEFGHJK"))); got != mac {
		t.Errorf("MAC = %s, want %s", got, mac)
	}
}
