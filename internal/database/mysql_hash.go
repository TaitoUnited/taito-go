package database

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
)

// mysqlHashRounds is the number of rounds of the caching_sha2_password
// hashes that taito computes, the default of MySQL
// (caching_sha2_password_digest_rounds). The hash names it in thousands.
const mysqlHashRounds = 5000

// mysqlSaltLength is the length of the salt of a caching_sha2_password
// hash, which MySQL fixes.
const mysqlSaltLength = 20

// cryptAlphabet is the alphabet of the encoding of crypt, which is also
// what the salts are made of: a salt of MySQL can hold any byte but NUL
// and $, and these need no quoting in a statement.
const cryptAlphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// mysqlPasswordHash returns the caching_sha2_password hash of password,
// the form in which MySQL stores it. A statement that sets the password of
// a user carries the hash, with IDENTIFIED WITH caching_sha2_password AS,
// instead of the password: the server stores a hash that it is given as it
// is, and no log, audit plugin or proxy on the way sees the password.
func mysqlPasswordHash(password string) (string, error) {
	random := make([]byte, mysqlSaltLength)

	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("make a salt: %w", err)
	}

	salt := make([]byte, mysqlSaltLength)

	for index, value := range random {
		salt[index] = cryptAlphabet[int(value)%len(cryptAlphabet)]
	}

	return mysqlPasswordHashWith(password, salt), nil
}

// mysqlPasswordHashWith returns the hash of password with salt:
// $A$ROUNDS$SALTHASH, with the rounds in thousands as three hexadecimal
// digits and the SHA-256 crypt digest of the password after the salt.
func mysqlPasswordHashWith(password string, salt []byte) string {
	return fmt.Sprintf(
		"$A$%03X$%s%s",
		mysqlHashRounds/1000,
		salt,
		sha256Crypt([]byte(password), salt, mysqlHashRounds),
	)
}

// sha256Crypt returns the digest of the SHA-256 scheme of crypt(3), as
// Ulrich Drepper specified it ("Unix crypt using SHA-256 and SHA-512"),
// in the encoding of crypt: 43 characters.
func sha256Crypt(password, salt []byte, rounds int) string {
	sum := func(parts ...[]byte) []byte {
		hash := sha256.New()

		for _, part := range parts {
			hash.Write(part)
		}

		return hash.Sum(nil)
	}

	// fill returns length bytes of block, repeated.
	fill := func(block []byte, length int) []byte {
		out := make([]byte, 0, length)

		for len(out) < length {
			out = append(out, block[:min(len(block), length-len(out))]...)
		}

		return out
	}

	alternate := sum(password, salt, password)

	first := sha256.New()
	first.Write(password)
	first.Write(salt)
	first.Write(fill(alternate, len(password)))

	for bits := len(password); bits > 0; bits >>= 1 {
		if bits&1 == 1 {
			first.Write(alternate)
		} else {
			first.Write(password)
		}
	}

	digest := first.Sum(nil)

	repeated := sha256.New()

	for range password {
		repeated.Write(password)
	}

	passwordBytes := fill(repeated.Sum(nil), len(password))

	repeated = sha256.New()

	for range 16 + int(digest[0]) {
		repeated.Write(salt)
	}

	saltBytes := fill(repeated.Sum(nil), len(salt))

	for round := range rounds {
		hash := sha256.New()

		if round%2 == 1 {
			hash.Write(passwordBytes)
		} else {
			hash.Write(digest)
		}

		if round%3 != 0 {
			hash.Write(saltBytes)
		}

		if round%7 != 0 {
			hash.Write(passwordBytes)
		}

		if round%2 == 1 {
			hash.Write(digest)
		} else {
			hash.Write(passwordBytes)
		}

		digest = hash.Sum(nil)
	}

	// crypt encodes three bytes as four characters, least significant
	// bits first, in this order of the bytes.
	out := make([]byte, 0, 43)
	encode := func(high, middle, low byte, characters int) {
		word := uint(high)<<16 | uint(middle)<<8 | uint(low)

		for range characters {
			out = append(out, cryptAlphabet[word&0x3f])
			word >>= 6
		}
	}

	for _, group := range [][3]int{
		{0, 10, 20}, {21, 1, 11}, {12, 22, 2}, {3, 13, 23}, {24, 4, 14},
		{15, 25, 5}, {6, 16, 26}, {27, 7, 17}, {18, 28, 8}, {9, 19, 29},
	} {
		encode(digest[group[0]], digest[group[1]], digest[group[2]], 4)
	}

	encode(0, digest[31], digest[30], 3)

	return string(out)
}
