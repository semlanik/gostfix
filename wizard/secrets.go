package wizard

import (
	"crypto/rand"
	"errors"
	"math/big"
)

const passwordAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

func GeneratePassword(n int) (string, error) {
	if n < 8 {
		return "", errors.New("password must be at least 8 characters")
	}
	password := make([]byte, n)
	max := big.NewInt(int64(len(passwordAlphabet)))
	for i := range password {
		index, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		password[i] = passwordAlphabet[index.Int64()]
	}
	return string(password), nil
}
