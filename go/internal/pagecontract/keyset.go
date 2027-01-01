package pagecontract

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
)

// ErrInvalidKeyset reports a malformed token or a mismatch with the current
// generated list, ordering revision, or canonical arguments.
var ErrInvalidKeyset = errors.New("generated list cursor is invalid")

// KeysetRequest identifies a generated list and its normalized request.
type KeysetRequest struct {
	Operation string
	Revision  string
	Arguments json.RawMessage
}

type keysetToken struct {
	Version     uint8           `json:"v"`
	Operation   string          `json:"op"`
	Revision    string          `json:"order"`
	Fingerprint [32]byte        `json:"args"`
	Position    json.RawMessage `json:"position"`
}

const keysetTokenVersion = 1

// EncodeKeyset serializes a nonempty tuple of client-readable order values.
// The checksum detects corruption. The read itself must apply caller policy.
func EncodeKeyset(request KeysetRequest, position json.RawMessage) (string, error) {
	if request.Operation == "" || request.Revision == "" || !validPosition(position) {
		return "", ErrInvalidKeyset
	}
	data, err := json.Marshal(keysetToken{
		Version: keysetTokenVersion, Operation: request.Operation, Revision: request.Revision,
		Fingerprint: sha256.Sum256(request.Arguments), Position: position,
	})
	if err != nil {
		return "", ErrInvalidKeyset
	}
	checksum := sha256.Sum256(data)
	payload := append(data, checksum[:]...)
	if base64.RawURLEncoding.EncodedLen(len(payload)) > MaxTokenBytes {
		return "", ErrInvalidKeyset
	}
	return base64.RawURLEncoding.EncodeToString(payload), nil
}

// DecodeKeyset validates a token for the current generated list and returns
// its exact JSON values for validation with the list's typed scalar codecs.
func DecodeKeyset(request KeysetRequest, token string) (json.RawMessage, error) {
	if len(token) == 0 || len(token) > MaxTokenBytes {
		return nil, ErrInvalidKeyset
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(decoded) <= sha256.Size || base64.RawURLEncoding.EncodedLen(len(decoded)) != len(token) {
		return nil, ErrInvalidKeyset
	}
	data, tail := decoded[:len(decoded)-sha256.Size], decoded[len(decoded)-sha256.Size:]
	checksum := sha256.Sum256(data)
	if !bytes.Equal(checksum[:], tail) {
		return nil, ErrInvalidKeyset
	}
	var cursor keysetToken
	if err := json.Unmarshal(data, &cursor); err != nil || cursor.Version != keysetTokenVersion ||
		cursor.Operation != request.Operation || cursor.Revision != request.Revision ||
		cursor.Fingerprint != sha256.Sum256(request.Arguments) || !validPosition(cursor.Position) {
		return nil, ErrInvalidKeyset
	}
	return cursor.Position, nil
}

func validPosition(position json.RawMessage) bool {
	if len(position) == 0 || len(position) > MaxCheckpointBytes {
		return false
	}
	var values []json.RawMessage
	return json.Unmarshal(position, &values) == nil && len(values) != 0
}
