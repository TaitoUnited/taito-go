package database

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

// scramIterations is the iteration count of the SCRAM-SHA-256 verifiers
// that taito computes, the default of PostgreSQL (scram_iterations).
const scramIterations = 4096

// scramSaltLength is the length of the salt in bytes, as PostgreSQL uses.
const scramSaltLength = 16

// scramVerifier returns the SCRAM-SHA-256 verifier of password, the form in
// which PostgreSQL stores a password, so that the statement that sets the
// password of a role carries the verifier instead of the password: a server
// that logs the statement records no password. PostgreSQL stores a
// verifier that it is given as it is, whatever password_encryption says.
//
// PostgreSQL prepares a password with SASLprep before it derives the
// verifier, which leaves an ASCII password unchanged. ok is false for any
// other password, whose verifier taito cannot compute the way the server
// does.
func scramVerifier(password string) (verifier string, ok bool, err error) {
	if !ascii(password) {
		return "", false, nil
	}

	salt := make([]byte, scramSaltLength)

	if _, err := rand.Read(salt); err != nil {
		return "", false, fmt.Errorf("generate a salt for a password: %w", err)
	}

	return scramVerifierWith(password, salt, scramIterations), true, nil
}

// scramVerifierWith returns the verifier of password with salt and
// iterations: SCRAM-SHA-256$ITERATIONS:SALT$STOREDKEY:SERVERKEY, as RFC 7677
// and PostgreSQL define it.
func scramVerifierWith(password string, salt []byte, iterations int) string {
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)

	if err != nil {
		// pbkdf2 fails only for a key length that FIPS 140 mode refuses,
		// which sha256.Size is not.
		panic(err)
	}

	mac := func(key []byte, message string) []byte {
		hash := hmac.New(sha256.New, key)
		hash.Write([]byte(message))

		return hash.Sum(nil)
	}

	stored := sha256.Sum256(mac(salted, "Client Key"))
	encode := base64.StdEncoding.EncodeToString

	return fmt.Sprintf(
		"SCRAM-SHA-256$%d:%s$%s:%s",
		iterations,
		encode(salt),
		encode(stored[:]),
		encode(mac(salted, "Server Key")),
	)
}

// ascii reports whether value has only ASCII characters.
func ascii(value string) bool {
	for i := range len(value) {
		if value[i] >= 0x80 {
			return false
		}
	}

	return true
}
