package upload

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// keychainService names the Keychain item holding the upload token.
const keychainService = "framelog-upload"

// The characters a token may have. It is typed into `security -i`, so nothing
// that could end a word or start another command.
var tokenRE = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{16,512}$`)

// ErrInvalidToken is returned for a token that can't be stored.
var ErrInvalidToken = errors.New("the token must be 16 or more letters, digits or ._~+/=-")

// FindSecurity returns the path to macOS's security tool.
func FindSecurity() (string, error) {
	const path = "/usr/bin/security"
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	return exec.LookPath("security")
}

// ReadToken returns the stored upload token, or "" when there is none.
func ReadToken(securityPath string) string {
	if securityPath == "" {
		return ""
	}
	out, err := exec.Command(securityPath, "find-generic-password", "-s", keychainService, "-a", keychainService, "-w").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// SaveToken stores the token. It goes in on stdin, never as an argument, which
// other processes could read.
func SaveToken(securityPath, token string) error {
	if !tokenRE.MatchString(token) {
		return ErrInvalidToken
	}
	cmd := exec.Command(securityPath, "-i")
	cmd.Stdin = strings.NewReader(fmt.Sprintf(
		"add-generic-password -U -s %s -a %s -w %s\n", keychainService, keychainService, token))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("keychain: %w: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	// -i can exit 0 after a failed command.
	if ReadToken(securityPath) != token {
		return fmt.Errorf("keychain: the token was not saved: %s", bytes.TrimSpace(stderr.Bytes()))
	}
	return nil
}
