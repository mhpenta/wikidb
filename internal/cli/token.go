package cli

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"strings"
)

// minTokenLength refuses a token that could be guessed. A token this program
// makes is 64 characters.
const minTokenLength = 24

// checkTokenSource validates the bearer token source before the database is
// opened. A token file wins over the environment. When a named token file does
// not exist yet, createFile is true and no file is written until startup is
// ready to serve.
func checkTokenSource(file, fromEnvironment string, logger *slog.Logger) (token string, createFile bool, err error) {
	if file == "" {
		token := strings.TrimSpace(fromEnvironment)
		if token == "" {
			return "", false, fmt.Errorf("serve needs a token: give --token-file, or set $%s", tokenVariable)
		}
		return token, false, checkToken(token, "$"+tokenVariable)
	}
	f, err := os.Open(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", true, nil
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Mode().Perm()&0o077 != 0 {
		logger.Warn("the token file can be read by other users of this machine", "file", file, "mode", info.Mode().Perm().String())
	}
	content, err := io.ReadAll(f)
	if err != nil {
		return "", false, err
	}
	token = strings.TrimSpace(string(content))
	return token, false, checkToken(token, file)
}

func checkToken(token, from string) error {
	if len(token) < minTokenLength {
		return fmt.Errorf("the token in %s has %d characters, and needs at least %d. Use a longer one, or give --token-file a file that does not exist to have one made", from, len(token), minTokenLength)
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return fmt.Errorf("the token in %s holds a space or a line break", from)
	}
	return nil
}

func newTokenFile(file string, logger *slog.Logger) (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	token := hex.EncodeToString(random)
	// O_EXCL keeps this from replacing a file that appeared in the meantime.
	created, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("make the token file: %w", err)
	}
	if _, err := created.WriteString(token + "\n"); err != nil {
		created.Close()
		return "", fmt.Errorf("write the token file: %w", err)
	}
	if err := created.Close(); err != nil {
		return "", fmt.Errorf("write the token file: %w", err)
	}
	logger.Info("made a new token", "file", file)
	return token, nil
}
