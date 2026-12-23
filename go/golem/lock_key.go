package golem

import (
	"encoding/binary"
	"fmt"
	"unicode/utf8"
)

const maxLockKeyBytes = 256

// LockKey names an application lock taken by a transaction's LockKeys. Build one
// with NewLockKey or MustLockKey; the zero value is not a valid key.
type LockKey struct{ identity string }

// NewLockKey builds a lock key from a namespace and further parts. Every
// component must be non-empty valid UTF-8, and together they may hold at most
// 256 bytes; otherwise it returns a P4_LOCK_KEY error. Components keep their
// boundaries, so ("a", "bc") and ("ab", "c") are different keys.
func NewLockKey(namespace string, parts ...string) (LockKey, error) {
	components := append([]string{namespace}, parts...)
	total := 0
	identity := make([]byte, 0, len(components)*2+len(namespace))
	for index, component := range components {
		if component == "" {
			return LockKey{}, fmt.Errorf("P4_LOCK_KEY: component %d is empty", index)
		}
		if !utf8.ValidString(component) {
			return LockKey{}, fmt.Errorf("P4_LOCK_KEY: component %d is not valid UTF-8", index)
		}
		total += len(component)
		if total > maxLockKeyBytes {
			return LockKey{}, fmt.Errorf("P4_LOCK_KEY: lock key exceeds %d bytes", maxLockKeyBytes)
		}
		identity = binary.AppendUvarint(identity, uint64(len(component)))
		identity = append(identity, component...)
	}
	return LockKey{identity: string(identity)}, nil
}

// MustLockKey is NewLockKey for inputs known to be valid: it panics instead of
// returning the error.
func MustLockKey(namespace string, parts ...string) LockKey {
	key, err := NewLockKey(namespace, parts...)
	if err != nil {
		panic(err)
	}
	return key
}

// RuntimeLockKeyIdentity returns the key's encoded identity, or a P4_LOCK_KEY
// error for a key not built by NewLockKey. It is called by the Golem runtime;
// applications do not call it directly.
func RuntimeLockKeyIdentity(key LockKey) (string, error) {
	if key.identity == "" {
		return "", fmt.Errorf("P4_LOCK_KEY: lock key was not built by NewLockKey")
	}
	return key.identity, nil
}
