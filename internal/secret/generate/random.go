// Package generate creates credentials locally using the OS random source.
package generate

import (
	"crypto/rand"
	_ "embed"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync"
)

const (
	stringAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	symbols        = "!@#$%^&*_-+="
)

//go:embed eff_large_wordlist.txt
var effList string

var words = sync.OnceValue(func() []string {
	fields := strings.Fields(effList)
	list := make([]string, 0, len(fields)/2)

	for i := 1; i < len(fields); i += 2 {
		if !strings.ContainsRune(fields[i], '-') {
			list = append(list, fields[i])
		}
	}

	return list
})

// Check reports whether Random accepts kind and args, without generating a
// value, such as for a plan.
func Check(kind string, args []string) error {
	switch kind {
	case "string":
		_, err := count(args, 40, 4096)
		return err
	case "words":
		_, err := count(args, 6, 256)
		return err
	case "uuid":
		if len(args) != 0 {
			return fmt.Errorf("UUID generation takes no length")
		}

		return nil
	default:
		return fmt.Errorf("unknown random value type %q", kind)
	}
}

// Random accepts string, words, or uuid and an optional length or word count.
func Random(kind string, args []string) (string, error) {
	if err := Check(kind, args); err != nil {
		return "", err
	}

	switch kind {
	case "string":
		length, err := count(args, 40, 4096)

		if err != nil {
			return "", err
		}

		return randomString(length)
	case "words":
		length, err := count(args, 6, 256)

		if err != nil {
			return "", err
		}

		return randomWords(length)
	case "uuid":
		if len(args) != 0 {
			return "", fmt.Errorf("UUID generation takes no length")
		}

		return uuid(), nil
	default:
		return "", fmt.Errorf("unknown random value type %q", kind)
	}
}

func count(args []string, defaultCount, maxCount int) (int, error) {
	if len(args) == 0 {
		return defaultCount, nil
	}

	if len(args) == 1 {
		length, err := strconv.Atoi(args[0])

		if err == nil && length >= 1 && length <= maxCount {
			return length, nil
		}
	}

	return 0, fmt.Errorf("specify one count from 1 to %d", maxCount)
}

func randomString(length int) (string, error) {
	position, err := index(length)

	if err != nil {
		return "", err
	}

	value := make([]byte, length)

	for i := range value {
		alphabet := stringAlphabet

		if i == position {
			alphabet = symbols
		}

		j, err := index(len(alphabet))

		if err != nil {
			return "", err
		}

		value[i] = alphabet[j]
	}

	return string(value), nil
}

func randomWords(length int) (string, error) {
	list := words()
	selected := make([]string, length)

	for i := range selected {
		position, err := index(len(list))

		if err != nil {
			return "", err
		}

		selected[i] = list[position]
	}

	return strings.Join(selected, "-"), nil
}

func uuid() string {
	var value [16]byte

	rand.Read(value[:])
	value[6] = value[6]&0x0f | 0x40
	value[8] = value[8]&0x3f | 0x80

	return fmt.Sprintf("%x-%x-%x-%x-%x", value[:4], value[4:6], value[6:8], value[8:10], value[10:])
}

func index(size int) (int, error) {
	value, err := rand.Int(rand.Reader, big.NewInt(int64(size)))

	if err != nil {
		return 0, fmt.Errorf("sample random value: %w", err)
	}

	return int(value.Int64()), nil
}
