// Package driverdocs is the encrypted local-disk store for CoW Driver
// document files. Rows that describe the files live with their owners
// (cow_driver_documents for the retired application flow,
// cow_driver_labelled_documents for CPO uploads).
package driverdocs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/security"
	"github.com/google/uuid"
)

// DocumentStore keeps Driver document files on local disk, each one sealed
// with AES-256-GCM. The additional data binds a ciphertext to its file ID, so
// a file copied over another one fails to open. Files are written once and
// never modified; a replacement gets a new file ID.
type DocumentStore struct {
	root string
	box  *security.SecretBox
}

var storageKeyPattern = regexp.MustCompile(`^[0-9a-f-]{36}/[0-9a-f-]{36}\.enc$`)

// NewDocumentStore opens (and creates, mode 0700) the storage root. key must
// be exactly 32 bytes.
func NewDocumentStore(root, keyID string, key []byte) (*DocumentStore, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("driver document storage root is required")
	}
	if len(key) != 32 {
		return nil, errors.New("driver document encryption key must be 32 bytes")
	}
	if strings.TrimSpace(keyID) == "" || len(keyID) > 32 {
		return nil, errors.New("driver document encryption key ID must be 1 to 32 characters")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve driver document storage root: %w", err)
	}
	if err := os.MkdirAll(absolute, 0o700); err != nil {
		return nil, fmt.Errorf("create driver document storage root: %w", err)
	}
	info, err := os.Lstat(absolute)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("driver document storage root is not a plain directory")
	}
	box, err := security.NewSecretBox(keyID, key)
	if err != nil {
		return nil, err
	}
	return &DocumentStore{root: absolute, box: box}, nil
}

// KeyID names the key new files are sealed with.
func (store *DocumentStore) KeyID() string { return store.box.KeyID() }

func fileAdditionalData(fileID uuid.UUID) []byte {
	return []byte("cow-driver-document-file:" + fileID.String())
}

func (store *DocumentStore) path(key string) (string, error) {
	if !storageKeyPattern.MatchString(key) {
		return "", errors.New("invalid driver document storage key")
	}
	return filepath.Join(store.root, filepath.FromSlash(key)), nil
}

// Put seals content and writes it atomically under <cpo_id>/<file_id>.enc.
func (store *DocumentStore) Put(cpoID, fileID uuid.UUID, content []byte) (string, error) {
	key := cpoID.String() + "/" + fileID.String() + ".enc"
	final, err := store.path(key)
	if err != nil {
		return "", err
	}
	sealed, err := store.box.Seal(content, fileAdditionalData(fileID))
	if err != nil {
		return "", err
	}
	directory := filepath.Dir(final)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", fmt.Errorf("create driver document directory: %w", err)
	}
	temporary, err := os.CreateTemp(directory, ".upload-*")
	if err != nil {
		return "", fmt.Errorf("create driver document file: %w", err)
	}
	name := temporary.Name()
	defer os.Remove(name)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return "", err
	}
	if _, err := temporary.Write(sealed); err != nil {
		temporary.Close()
		return "", fmt.Errorf("write driver document file: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return "", err
	}
	if err := temporary.Close(); err != nil {
		return "", err
	}
	if _, err := os.Lstat(final); err == nil {
		return "", errors.New("driver document file already exists")
	}
	if err := os.Rename(name, final); err != nil {
		return "", fmt.Errorf("store driver document file: %w", err)
	}
	return key, nil
}

// Get reads and opens one file.
func (store *DocumentStore) Get(key string, fileID uuid.UUID) ([]byte, error) {
	path, err := store.path(key)
	if err != nil {
		return nil, err
	}
	sealed, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read driver document file: %w", err)
	}
	content, err := store.box.Open(sealed, fileAdditionalData(fileID))
	if err != nil {
		return nil, fmt.Errorf("open driver document file: %w", err)
	}
	return content, nil
}

// Delete removes a file; a file that is already gone is not an error.
func (store *DocumentStore) Delete(key string) error {
	path, err := store.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
