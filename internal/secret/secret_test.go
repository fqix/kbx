package secret

import (
	"bytes"
	"errors"
	"testing"
)

type memKeyStore struct{ v string }

func (m *memKeyStore) Get() (string, error) {
	if m.v == "" {
		return "", ErrNotFound
	}
	return m.v, nil
}

func (m *memKeyStore) Set(v string) error { m.v = v; return nil }

func TestLoadOrCreateMasterKey(t *testing.T) {
	ks := &memKeyStore{}
	if _, err := LoadMasterKey(ks); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound for an empty keyring, got %v", err)
	}
	k1, err := LoadOrCreateMasterKey(ks)
	if err != nil {
		t.Fatal(err)
	}
	k2, err := LoadOrCreateMasterKey(ks)
	if err != nil {
		t.Fatal(err)
	}
	if len(k1) != KeySize || !bytes.Equal(k1, k2) {
		t.Fatalf("the second call should return the same key")
	}
}

func TestLoadMasterKeyInvalid(t *testing.T) {
	if _, err := LoadMasterKey(&memKeyStore{v: "not-base64!"}); !errors.Is(err, ErrKeyringAccess) {
		t.Fatalf("want ErrKeyringAccess for an invalid format, got %v", err)
	}
}

func TestCipher(t *testing.T) {
	key := bytes.Repeat([]byte{7}, KeySize)
	c, err := NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	blob, err := c.Seal("id-1", []byte("token-abc"))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := c.Open("id-1", blob)
	if err != nil || string(pt) != "token-abc" {
		t.Fatalf("round trip failed: %q %v", pt, err)
	}
	if _, err := c.Open("id-2", blob); err == nil {
		t.Fatal("decrypting with a different ID should fail")
	}
	blob[len(blob)-1] ^= 1
	if _, err := c.Open("id-1", blob); err == nil {
		t.Fatal("decrypting altered data should fail")
	}
	other, _ := NewCipher(bytes.Repeat([]byte{8}, KeySize))
	blob2, _ := c.Seal("id-1", []byte("x"))
	if _, err := other.Open("id-1", blob2); err == nil {
		t.Fatal("decrypting with the wrong key should fail")
	}
	if _, err := NewCipher([]byte("short")); err == nil {
		t.Fatal("a wrong key length should be an error")
	}
}
