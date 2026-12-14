package database

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

// TestSCRAMVerifierMatchesRFC7677 derives the keys of the example exchange
// of RFC 7677 and checks the client proof and server signature of that
// exchange against them.
func TestSCRAMVerifierMatchesRFC7677(t *testing.T) {
	salt, _ := base64.StdEncoding.DecodeString("W22ZaJ0SNY7soEsUEjb6gQ==")
	verifier := scramVerifierWith("pencil", salt, 4096)

	header, keys, found := strings.Cut(verifier, "$")
	header2, keys, found2 := strings.Cut(keys, "$")

	if !found || !found2 || header != "SCRAM-SHA-256" ||
		header2 != "4096:W22ZaJ0SNY7soEsUEjb6gQ==" {
		t.Fatalf("verifier = %q", verifier)
	}

	storedText, serverText, _ := strings.Cut(keys, ":")
	stored, _ := base64.StdEncoding.DecodeString(storedText)
	server, _ := base64.StdEncoding.DecodeString(serverText)

	auth := "n=user,r=rOprNGfwEbeRWgbNEkqO," +
		"r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0,s=W22ZaJ0SNY7soEsUEjb6gQ==,i=4096," +
		"c=biws,r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0"
	mac := func(key []byte) []byte {
		hash := hmac.New(sha256.New, key)
		hash.Write([]byte(auth))

		return hash.Sum(nil)
	}

	proof, _ := base64.StdEncoding.DecodeString("dHzbZapWIk4jUhN+Ute9ytag9zjfMHgsqmmiz7AndVQ=")
	signature := mac(stored)
	client := make([]byte, len(proof))

	for i := range proof {
		client[i] = proof[i] ^ signature[i]
	}

	if sum := sha256.Sum256(client); !hmac.Equal(sum[:], stored) {
		t.Fatal("the stored key does not verify the client proof of RFC 7677")
	}

	got := base64.StdEncoding.EncodeToString(mac(server))

	if got != "6rriTRBi23WpRR/wtup+mMhUZUn/dB5nLTJRsjl95G4=" {
		t.Fatalf("server signature = %s", got)
	}
}

func TestSCRAMVerifierSaltsEachPassword(t *testing.T) {
	first, ok, err := scramVerifier("same password")
	second, _, _ := scramVerifier("same password")

	if err != nil || !ok || first == second || !strings.HasPrefix(first, "SCRAM-SHA-256$4096:") {
		t.Fatalf("verifiers %q and %q (ok %t, error %v)", first, second, ok, err)
	}

	if strings.Contains(first, "same password") {
		t.Fatal("the verifier contains the password")
	}

	if _, ok, _ := scramVerifier("pässword"); ok {
		t.Fatal("computed the verifier of a password that SASLprep may change")
	}
}
