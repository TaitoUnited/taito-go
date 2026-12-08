// Package extprotocol holds the wire format of the extension protocols
// that both taito and the extension SDK (package ext) speak, so that the
// SDK exports only what extensions use.
package extprotocol

import (
	"encoding/base64"
	"errors"
	"fmt"
	"unicode/utf8"
)

// SecretRequest is a secret store provider request as sent on stdin.
type SecretRequest struct {
	Protocol    int    `json:"protocol"`
	Name        string `json:"name"`
	Namespace   string `json:"namespace,omitempty"`
	Method      string `json:"method,omitempty"`
	Location    string `json:"location,omitempty"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	// Value is the value of a write, encoded with EncodeValue.
	Value    string `json:"value,omitempty"`
	Encoding string `json:"encoding,omitempty"`
}

// SecretResponse is a provider's answer on stdout. Found tells whether a
// read or delete found the secret; a write answers true. Value is the
// value of a read, encoded with EncodeValue.
type SecretResponse struct {
	Value    string `json:"value,omitempty"`
	Encoding string `json:"encoding,omitempty"`
	Found    bool   `json:"found"`
}

// EncodingBase64 marks base64-encoded values.
const EncodingBase64 = "base64"

// EncodeValue encodes a secret value for a request or response: text as
// it is, other data (such as binary file contents) base64-encoded with
// EncodingBase64.
func EncodeValue(value []byte) (text, encoding string) {
	if utf8.Valid(value) {
		return string(value), ""
	}

	return base64.StdEncoding.EncodeToString(value), EncodingBase64
}

// DecodeValue decodes a value that EncodeValue encoded.
func DecodeValue(text, encoding string) ([]byte, error) {
	switch encoding {
	case "":
		return []byte(text), nil
	case EncodingBase64:
		value, err := base64.StdEncoding.DecodeString(text)

		if err != nil {
			return nil, fmt.Errorf("invalid base64 value: %w", err)
		}

		return value, nil
	default:
		return nil, fmt.Errorf("unknown value encoding %q", encoding)
	}
}

// ErrSecret tells that a step outputs or asks for a secret that the
// project does not declare. Package ext exports it.
var ErrSecret = errors.New("unknown secret")

// UnknownSecretError wraps ErrSecret with the secret name.
func UnknownSecretError(name string) error {
	return fmt.Errorf("%w %q: declare it in the project configuration", ErrSecret, name)
}
