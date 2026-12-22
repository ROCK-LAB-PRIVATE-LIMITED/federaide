package gitauth

import (
	"bytes"
	"errors"
	"unicode"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
)

const scopedTokenPrefix = "fedlite-git-pat-v1\n"

// SaveToken stores the credential with its HTTPS destination in one keyring
// entry. An empty scoped entry also disables legacy fallback for that remote.
func SaveToken(ks *config.Keystore, key, target string, token []byte) error {
	defer clear(token)
	pat := bytes.TrimSpace(token)
	if bytes.ContainsFunc(pat, unicode.IsControl) {
		return errors.New(i18n.T("ide_git_invalid_credential", "Enter the Git username and token on single lines."))
	}
	raw := make([]byte, 0, len(scopedTokenPrefix)+len(target)+len(pat)+1)
	raw = append(raw, scopedTokenPrefix...)
	raw = append(raw, target...)
	raw = append(raw, '\n')
	raw = append(raw, pat...)
	defer clear(raw)
	return ks.SetSecret(key, raw)
}

// GetToken returns an owned buffer for one Git invocation. Legacy keyring entries are bound to their configured remote on first use.
func GetToken(ks *config.Keystore, key, target string) ([]byte, error) {
	raw, err := ks.GetSecret(key)
	if err != nil {
		clear(raw)
		return nil, err
	}
	scoped, ok := bytes.CutPrefix(raw, []byte(scopedTokenPrefix))
	if !ok {
		if err := SaveToken(ks, key, target, bytes.Clone(raw)); err != nil {
			clear(raw)
			return nil, err
		}
		return raw, nil
	}
	url, token, ok := bytes.Cut(scoped, []byte{'\n'})
	if !ok || !bytes.Equal(url, []byte(target)) {
		clear(raw)
		return nil, nil
	}
	n := copy(raw, token)
	clear(raw[n:])
	return raw[:n], nil
}
