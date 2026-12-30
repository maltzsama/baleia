// Package resultstore keeps stored query results encrypted in object storage.
// Each object has a random data key of its own; the key is sealed by the result
// keyring and kept in Baleia's database, never in the bucket, so deleting its
// row makes the object unreadable wherever copies of it are. Objects written
// before encryption have no ".enc" suffix and are read as they are.
package resultstore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/storage"
)

const (
	encryptedSuffix = ".enc"
	// sealedKeyAAD binds a sealed data key to its object.
	sealedKeyAAD = "query-result:"
	contentType  = "application/octet-stream"
	// cleanupTimeout bounds the removal of what a failed upload left behind.
	cleanupTimeout = 30 * time.Second
)

// legacyKey matches the layouts results were stored under before encryption:
// only these are served as stored.
var legacyKey = regexp.MustCompile(`^` + storage.ResultPrefix + `[^/]+/(result|[0-9]+/[0-9]+)\.arrow$`)

var (
	// ErrKeyUnavailable means the data key of a result exists but cannot be
	// opened: the encryption key that sealed it is no longer configured, or the
	// row was altered.
	ErrKeyUnavailable = errors.New("resultstore: the result's data key cannot be opened")
	// errGone reports a result whose data key was deleted.
	errGone = fmt.Errorf("resultstore: the result is no longer stored: %w", storage.ErrNotFound)
)

// ObjectReader reads byte ranges of one object.
type ObjectReader interface {
	io.ReaderAt
	Size() int64
}

// ObjectStore is what the store needs of object storage.
type ObjectStore interface {
	PutStream(ctx context.Context, key string, r io.Reader, contentType string) (int64, error)
	GetReader(ctx context.Context, key string) (io.ReadCloser, string, error)
	ReaderAt(ctx context.Context, key string) (ObjectReader, error)
	ListResults(ctx context.Context, fn func(storage.ResultObject) error) error
	DeleteResults(ctx context.Context, keys []string) (failed []string, err error)
}

// KeyStore keeps the sealed data keys.
type KeyStore interface {
	InsertResultKey(ctx context.Context, objectKey, sealed string, createdAt time.Time) error
	// ResultKey reports found=false for an object with no key.
	ResultKey(ctx context.Context, objectKey string) (sealed string, found bool, err error)
	DeleteResultKeys(ctx context.Context, objectKeys []string) error
	DeleteResultKeysBefore(ctx context.Context, cutoff time.Time, limit int) (int, error)
}

// ReaderAt is random access to the plaintext of one result. Size is the
// plaintext's.
type ReaderAt interface {
	io.Reader
	io.ReaderAt
	io.Seeker
	Size() int64
}

// Store writes and reads stored query results.
type Store struct {
	objects ObjectStore
	keys    KeyStore
	keyring *crypto.Keyring
}

// New builds a store. keyring must be a result keyring
// (crypto.NewResultKeyring).
func New(objects ObjectStore, keys KeyStore, keyring *crypto.Keyring) *Store {
	return &Store{objects: objects, keys: keys, keyring: keyring}
}

// Put encrypts r and stores it under a key no other attempt uses, so a retry
// never overwrites what another wrote. It returns the object key and the number
// of plaintext bytes. The sealed data key is saved before the upload; when
// either fails, or r does, nothing readable is left. On failure r may not have
// been read to its end.
func (s *Store) Put(ctx context.Context, executionID string, position, resultIndex int, r io.Reader) (string, int64, error) {
	id, err := uuid.Parse(executionID)
	if err != nil || position < 0 || resultIndex < 0 {
		return "", 0, errors.New("resultstore: invalid execution, statement or result")
	}
	dataKey, suffix := make([]byte, keySize), make([]byte, 16)
	_, _ = rand.Read(dataKey) // never fails (crypto/rand)
	_, _ = rand.Read(suffix)
	objectKey := fmt.Sprintf("%s%s/%d/%d-%s.arrow%s",
		storage.ResultPrefix, id, position, resultIndex, hex.EncodeToString(suffix), encryptedSuffix)

	c, err := newBlockCipher(dataKey, objectKey)
	if err != nil {
		return "", 0, err
	}
	sealed, err := s.keyring.Seal(dataKey, sealedKeyAAD+objectKey)
	if err != nil {
		return "", 0, fmt.Errorf("resultstore: seal the data key: %w", err)
	}
	if err := s.keys.InsertResultKey(ctx, objectKey, sealed, time.Now().UTC()); err != nil {
		// The row may have been committed even so.
		s.discard(ctx, objectKey)
		return "", 0, fmt.Errorf("resultstore: save the data key: %w", err)
	}

	enc := newEncrypter(c, r)
	_, err = s.objects.PutStream(ctx, objectKey, enc, contentType)
	switch {
	case enc.failure != nil:
		// The source's error, whatever the store made of it.
		err = enc.failure
	case err == nil && !enc.done():
		err = errors.New("resultstore: the upload ended before the result did")
	}
	if err != nil {
		s.discard(ctx, objectKey)
		return "", 0, err
	}
	return objectKey, enc.plain, nil
}

// discard removes, best effort, what a failed Put left behind. The caller's
// context is often the reason it failed. What stays is deleted by retention.
func (s *Store) discard(ctx context.Context, objectKey string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	_ = s.keys.DeleteResultKeys(ctx, []string{objectKey})
	_, _ = s.objects.DeleteResults(ctx, []string{objectKey})
}

// Reseal returns the sealed data key of an object under the keyring's current
// key, for a rotation.
func Reseal(keyring *crypto.Keyring, objectKey, sealed string) (string, error) {
	dataKey, err := keyring.Open(sealed, sealedKeyAAD+objectKey)
	if err != nil {
		return "", err
	}
	return keyring.Seal(dataKey, sealedKeyAAD+objectKey)
}

// cipherOf returns the block cipher of an encrypted object, or ok=false for a
// legacy one. The name alone decides which an object is, never its content.
func (s *Store) cipherOf(ctx context.Context, objectKey string) (c blockCipher, ok bool, err error) {
	if !strings.HasSuffix(objectKey, encryptedSuffix) {
		if !legacyKey.MatchString(objectKey) {
			return c, false, errors.New("resultstore: not the name of a stored result")
		}
		return c, false, nil
	}
	sealed, found, err := s.keys.ResultKey(ctx, objectKey)
	if err != nil {
		return c, false, fmt.Errorf("resultstore: read the data key: %w", err)
	}
	if !found {
		return c, false, errGone
	}
	dataKey, err := s.keyring.Open(sealed, sealedKeyAAD+objectKey)
	if err != nil {
		return c, false, fmt.Errorf("%w: %w", ErrKeyUnavailable, err)
	}
	c, err = newBlockCipher(dataKey, objectKey)
	if err != nil {
		return c, false, fmt.Errorf("%w: %w", ErrKeyUnavailable, err)
	}
	return c, true, nil
}

// Open reads a stored result front to back. A result that is no longer stored
// is storage.ErrNotFound. One whose start was altered, or that is another
// result's, fails here with ErrCorrupt; damage further on fails at the read
// that reaches it.
func (s *Store) Open(ctx context.Context, objectKey string) (io.ReadCloser, error) {
	c, encrypted, err := s.cipherOf(ctx, objectKey)
	if err != nil {
		return nil, err
	}
	body, _, err := s.objects.GetReader(ctx, objectKey)
	if err != nil {
		return nil, err
	}
	if !encrypted {
		return body, nil
	}
	d := newDecrypter(c, body)
	if err := d.prime(); err != nil {
		_ = body.Close()
		return nil, err
	}
	return d, nil
}

// OpenReaderAt gives random access to a stored result. The reader lives as long
// as ctx.
func (s *Store) OpenReaderAt(ctx context.Context, objectKey string) (ReaderAt, error) {
	c, encrypted, err := s.cipherOf(ctx, objectKey)
	if err != nil {
		return nil, err
	}
	obj, err := s.objects.ReaderAt(ctx, objectKey)
	if err != nil {
		return nil, err
	}
	if !encrypted {
		return io.NewSectionReader(obj, 0, obj.Size()), nil
	}
	r, err := newBlockReader(c, obj, obj.Size())
	if err != nil {
		return nil, err
	}
	return io.NewSectionReader(r, 0, r.size), nil
}
