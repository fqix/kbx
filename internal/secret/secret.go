// Package secret manages the master key and uses it to encrypt credentials stored on disk.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/zalando/go-keyring"
)

const (
	// Service is the master key's service name in the system keyring.
	Service = "theseus.secret-store.v1"
	account = "master-key"
	// KeySize is the master key length (AES-256).
	KeySize = 32
)

var (
	// ErrNotFound means the keyring has no master key yet.
	ErrNotFound = errors.New("master key not found")
	// ErrKeyringAccess means reading or writing the system keyring failed (error code THESEUS_KEYRING_ACCESS_FAILED).
	ErrKeyringAccess = errors.New("THESEUS_KEYRING_ACCESS_FAILED")
)

// KeyStore stores the base64-encoded master key.
type KeyStore interface {
	Get() (string, error) // ErrNotFound if absent
	Set(value string) error
}

type systemKeyStore struct{}

// SystemKeyStore returns a KeyStore backed by the system keyring (macOS Keychain, Windows Credential Manager, Linux Secret Service).
func SystemKeyStore() KeyStore { return systemKeyStore{} }

func (systemKeyStore) Get() (string, error) {
	v, err := keyring.Get(Service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrKeyringAccess, err)
	}
	return v, nil
}

func (systemKeyStore) Set(value string) error {
	if err := keyring.Set(Service, account, value); err != nil {
		return fmt.Errorf("%w: %w", ErrKeyringAccess, err)
	}
	return nil
}

// LoadMasterKey reads the existing master key, or returns ErrNotFound. theseus-mcp only uses this.
func LoadMasterKey(ks KeyStore) ([]byte, error) {
	v, err := ks.Get()
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(v)
	if err != nil || len(key) != KeySize {
		return nil, fmt.Errorf("%w: invalid master key format", ErrKeyringAccess)
	}
	return key, nil
}

// LoadOrCreateMasterKey reads the master key, creating and saving one if absent. Only the GUI calls it.
func LoadOrCreateMasterKey(ks KeyStore) ([]byte, error) {
	key, err := LoadMasterKey(ks)
	if !errors.Is(err, ErrNotFound) {
		return key, err
	}
	key = make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate master key: %w", err)
	}
	if err := ks.Set(base64.StdEncoding.EncodeToString(key)); err != nil {
		return nil, err
	}
	return key, nil
}

// Cipher encrypts with AES-256-GCM, binding each ciphertext to its ID as additional data so ciphertexts cannot be swapped.
type Cipher struct {
	aead cipher.AEAD
}

// NewCipher creates a Cipher from the master key.
func NewCipher(key []byte) (*Cipher, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("master key must be %d bytes, got %d", KeySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create AES cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM: %w", err)
	}
	return &Cipher{aead: aead}, nil
}

// Seal encrypts and returns nonce|ciphertext.
func (c *Cipher) Seal(id string, plaintext []byte) ([]byte, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}
	return c.aead.Seal(nonce, nonce, plaintext, []byte(id)), nil
}

// Open decrypts the output of Seal; it fails if the ID does not match or the data was altered.
func (c *Cipher) Open(id string, blob []byte) ([]byte, error) {
	n := c.aead.NonceSize()
	if len(blob) < n {
		return nil, errors.New("ciphertext too short")
	}
	pt, err := c.aead.Open(nil, blob[:n], blob[n:], []byte(id))
	if err != nil {
		return nil, fmt.Errorf("decrypt %s: %w", id, err)
	}
	return pt, nil
}
