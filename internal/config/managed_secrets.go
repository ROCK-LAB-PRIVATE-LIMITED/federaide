package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/zalando/go-keyring"
)

const managedSecretsKey = "user_managed_secrets_v1"

var mnemonicPattern = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_-]{0,63}$")
var ErrInvalidMnemonic = errors.New("invalid secret mnemonic")

// The entire registry lives in one keyring entry. A locked or unreadable
// registry must never be mistaken for an empty one at a provider boundary.
type managedSecrets map[string]map[string]string

func (k *Keystore) managedSecretsBackend(create bool) (string, error) {
	marker := filepath.Join(filepath.Dir(k.fallbackPath), "managed-secrets.backend")
	raw, err := os.ReadFile(marker)
	if err == nil {
		switch string(raw) {
		case "os", "encrypted":
			return string(raw), nil
		default:
			return "", errors.New("invalid managed secret backend")
		}
	}
	if !errors.Is(err, os.ErrNotExist) || !create {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	backend := "encrypted"
	if k.IsOSKeychainAvailable() {
		backend = "os"
	}
	return backend, AtomicWriteFile(marker, []byte(backend), 0o600)
}

func (k *Keystore) readManagedSecretEntry(backend string) ([]byte, error) {
	if backend == "os" {
		if forceDisableOSKeychain.Load() {
			return nil, ErrKeystoreLocked
		}
		value, err := k.getOSSecret(managedSecretsKey)
		if errors.Is(err, keyring.ErrNotFound) {
			return nil, ErrSecretNotFound
		}
		return []byte(value), err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.unlocked {
		return nil, ErrKeystoreLocked
	}
	current, err := os.ReadFile(k.fallbackPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	k.fallbackCache, k.fallbackLoaded = current, true
	entries, err := k.readFallbackMapLocked()
	if err != nil {
		return nil, err
	}
	defer wipeSecretValues(entries)
	raw, ok := entries[managedSecretsKey]
	if !ok {
		return nil, ErrSecretNotFound
	}
	var value SecretBytes
	if err := value.UnmarshalJSON(raw); err != nil {
		return nil, err
	}
	return value, nil
}

func (k *Keystore) loadManagedSecrets() (managedSecrets, error) {
	result := make(managedSecrets)
	if k == nil {
		return result, nil
	}
	backend, err := k.managedSecretsBackend(false)
	if err != nil || backend == "" {
		return result, err
	}
	raw, err := k.readManagedSecretEntry(backend)
	if errors.Is(err, ErrSecretNotFound) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	if err := json.Unmarshal(raw, &result); err != nil || result == nil {
		return nil, errors.New("invalid managed secret registry")
	}
	return result, nil
}

func (k *Keystore) storeManagedSecrets(registry managedSecrets) error {
	backend, err := k.managedSecretsBackend(true)
	if err != nil {
		return err
	}
	if len(registry) == 0 {
		if backend == "os" {
			err = k.deleteOSSecret(managedSecretsKey)
		} else {
			err = k.updateFallback(managedSecretsKey, nil, true)
		}
		if err != nil {
			return err
		}
		return os.Remove(filepath.Join(filepath.Dir(k.fallbackPath), "managed-secrets.backend"))
	}
	raw, err := json.Marshal(registry)
	if err != nil {
		return err
	}
	defer clear(raw)
	if backend == "os" {
		return k.setOSSecret(managedSecretsKey, string(raw))
	}
	return k.updateFallback(managedSecretsKey, QuoteSecret(raw), false)
}

func (k *Keystore) PurgeManagedSecrets(team string) error {
	k.managedSecretsMu.Lock()
	defer k.managedSecretsMu.Unlock()
	registry, err := k.loadManagedSecrets()
	if err != nil || len(registry[team]) == 0 {
		return err
	}
	delete(registry, team)
	return k.storeManagedSecrets(registry)
}

// ManagedSecretsConfigured is a cheap local check for callers on UI paths.
// A provider must still read the keyring at the outbound boundary.
func (k *Keystore) ManagedSecretsConfigured() bool {
	if k == nil {
		return false
	}
	_, err := os.Lstat(filepath.Join(filepath.Dir(k.fallbackPath), "managed-secrets.backend"))
	return !errors.Is(err, os.ErrNotExist)
}

func (k *Keystore) ManagedSecretNames(team string) ([]string, error) {
	k.managedSecretsMu.Lock()
	defer k.managedSecretsMu.Unlock()
	registry, err := k.loadManagedSecrets()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(registry[team]))
	for name := range registry[team] {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

func (k *Keystore) UpdateManagedSecret(team, name string, value []byte) error {
	name = strings.ToLower(strings.TrimSpace(name))
	if team == "" || !mnemonicPattern.MatchString(name) || len(value) > 64<<10 || bytes.IndexByte(value, 0) >= 0 || !utf8.Valid(value) {
		return ErrInvalidMnemonic
	}
	k.managedSecretsMu.Lock()
	defer k.managedSecretsMu.Unlock()
	registry, err := k.loadManagedSecrets()
	if err != nil {
		return err
	}
	if len(value) == 0 {
		if _, exists := registry[team][name]; !exists {
			return ErrSecretNotFound
		}
		delete(registry[team], name)
		if len(registry[team]) == 0 {
			delete(registry, team)
		}
	} else {
		if registry[team] == nil {
			registry[team] = make(map[string]string)
		}
		for stored := range registry[team] {
			if stored != name && mnemonicEnvName(stored) == mnemonicEnvName(name) {
				return ErrInvalidMnemonic
			}
		}
		registry[team][name] = string(value)
	}
	return k.storeManagedSecrets(registry)
}

// SecretFilter redacts across all teams, including content copied between
// conversations. Expansion is available only for the explicitly scoped team.
type SecretFilter struct {
	mask   *strings.Replacer
	values []string
	team   map[string]string
}

func (k *Keystore) ManagedSecretFilter(team string) (SecretFilter, error) {
	if k != nil {
		if team == "" && k.paths != nil {
			team = k.paths.TeamDir()
		}
		k.managedSecretsMu.Lock()
		defer k.managedSecretsMu.Unlock()
	}
	registry, err := k.loadManagedSecrets()
	if err != nil {
		return SecretFilter{}, errors.New(i18n.T("secrets_redaction_unavailable", "Could not read the secret registry. No model request was sent."))
	}
	aliases := make(map[string]string)
	for scope, entries := range registry {
		for name, value := range entries {
			if value == "" {
				continue
			}
			alias := "%" + name + "%"
			preferred, exists := aliases[value]
			if scope != team {
				alias = "[redacted]"
			}
			if !exists || alias != "[redacted]" && (preferred == "[redacted]" || alias < preferred) {
				aliases[value] = alias
			}
		}
	}
	f := SecretFilter{team: registry[team]}
	for value := range aliases {
		f.values = append(f.values, value)
	}
	slices.SortFunc(f.values, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	pairs := make([]string, 0, 2*len(f.values))
	for _, value := range f.values {
		label := aliases[value]
		if f.Contains(label) {
			label = "[redacted]"
			if f.Contains(label) {
				label = ""
			}
		}
		pairs = append(pairs, value, label)
	}
	if len(pairs) != 0 {
		f.mask = strings.NewReplacer(pairs...)
	}
	return f, nil
}

func (f SecretFilter) Contains(text string) bool {
	for _, value := range f.values {
		if strings.Contains(text, value) {
			return true
		}
	}
	return false
}

func (k *Keystore) RedactManagedText(team, text string) string {
	if !k.ManagedSecretsConfigured() {
		return text
	}
	filter, err := k.ManagedSecretFilter(team)
	if err != nil {
		return err.Error()
	}
	return filter.Redact(text)
}

// RedactStream filters a cumulative stream before displaying a snapshot.
func (f SecretFilter) RedactStream(text string, final bool) string {
	text = f.Redact(text)
	if final {
		return text
	}
	held := 0
	for _, value := range f.values {
		for n := min(len(value)-1, len(text)); n > held; n-- {
			if strings.HasSuffix(text, value[:n]) {
				held = n
				break
			}
		}
	}
	return text[:len(text)-held]
}

// RedactFile preserves clean binary data and returns a scrubbed copy of text.
func (f SecretFilter) RedactFile(raw []byte, jsonFile bool) ([]byte, error) {
	if !f.HasSecrets() {
		return raw, nil
	}
	if jsonFile && json.Valid(raw) {
		return f.RedactJSON(raw)
	}
	if !f.Contains(string(raw)) {
		return raw, nil
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return nil, errors.New(i18n.T("secrets_binary_export", "A binary file contains a registered secret and cannot be safely redacted."))
	}
	return []byte(f.Redact(string(raw))), nil
}

func (f SecretFilter) CopyRedactedFile(dst io.Writer, src io.ReadSeeker, jsonFile bool) error {
	if !f.HasSecrets() {
		_, err := io.Copy(dst, src)
		return err
	}
	if !jsonFile {
		found, err := f.ContainsReader(src)
		if err != nil {
			return err
		}
		if _, err := src.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if !found {
			_, err := io.Copy(dst, src)
			return err
		}
	}
	raw, err := io.ReadAll(src)
	if err != nil {
		return err
	}
	clean, err := f.RedactFile(raw, jsonFile)
	if err != nil {
		return err
	}
	_, err = dst.Write(clean)
	return err
}

func (f SecretFilter) HasSecrets() bool {
	return len(f.values) != 0
}

// ContainsReader checks consecutive chunks while retaining enough bytes to
// detect a secret that spans a chunk boundary.
func (f SecretFilter) ContainsReader(r io.Reader) (bool, error) {
	if !f.HasSecrets() {
		return false, nil
	}
	overlap := len(f.values[0]) - 1
	buf := make([]byte, overlap+32*1024)
	kept := 0
	for {
		n, err := io.ReadFull(r, buf[kept:])
		data := buf[:kept+n]
		for _, value := range f.values {
			if bytes.Contains(data, []byte(value)) {
				return true, nil
			}
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		kept = copy(buf, data[max(0, len(data)-overlap):])
	}
}

func (f SecretFilter) Redact(text string) string {
	if f.mask == nil {
		return text
	}
	text = f.mask.Replace(text)
	// A replacement can bring two fragments of a secret together.
	if f.Contains(text) {
		return ""
	}
	return text
}

var mnemonicReference = regexp.MustCompile("%[a-zA-Z_][a-zA-Z0-9_-]{0,63}%")

func (f SecretFilter) Expand(text string) string {
	return mnemonicReference.ReplaceAllStringFunc(text, func(token string) string {
		if value, ok := f.team[strings.ToLower(token[1:len(token)-1])]; ok {
			return value
		}
		return token
	})
}

func (f SecretFilter) RedactArguments(args map[string]any) map[string]any {
	if !f.HasSecrets() || args == nil {
		return args
	}
	// Clone first so sanitizing a display or outbound copy cannot mutate
	// the original tool call.
	raw, err := json.Marshal(args)
	if err != nil {
		return nil
	}
	clean, err := f.RedactJSON(raw)
	if err != nil {
		return nil
	}
	var output map[string]any
	if json.Unmarshal(clean, &output) != nil {
		return nil
	}
	return output
}

func (f SecretFilter) RedactJSON(raw []byte) ([]byte, error) {
	if f.mask == nil {
		return raw, nil
	}
	// Most payloads, especially multipart image messages, need no second
	// JSON buffer. Check each escaping layer before allocating a decoded tree.
	if !bytes.Contains(raw, []byte(`\u`)) && !f.mightContainJSONSecret(raw) {
		return raw, nil
	}
	value, err := secretJSONValue(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(f.redactValue(value, 0))
}

func (f SecretFilter) mightContainJSONSecret(raw []byte) bool {
	for _, secret := range f.values {
		for depth := 0; depth <= 5; depth++ {
			if bytes.Contains(raw, []byte(secret)) {
				return true
			}
			quoted, _ := json.Marshal(secret)
			escaped := string(quoted[1 : len(quoted)-1])
			if escaped == secret {
				break
			}
			secret = escaped
		}
	}
	return false
}

func secretJSONValue(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value, extra any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if decoder.Decode(&extra) != io.EOF {
		return nil, errors.New("unexpected content after JSON value")
	}
	return value, nil
}

func (f SecretFilter) redactValue(value any, depth int) any {
	switch v := value.(type) {
	case string:
		if redacted := f.Redact(v); redacted != v {
			return redacted
		}
		// Historical tool calls contain JSON encoded inside a JSON string.
		trimmed := strings.TrimSpace(v)
		if depth < 4 && (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) {
			if nested, err := secretJSONValue([]byte(trimmed)); err == nil {
				if clean, err := json.Marshal(f.redactValue(nested, depth+1)); err == nil {
					return string(clean)
				}
			}
		}
		return f.Redact(v)
	case json.Number:
		if clean := f.Redact(string(v)); clean != string(v) {
			return clean
		}
	case []any:
		for i := range v {
			v[i] = f.redactValue(v[i], depth)
		}
	case map[string]any:
		out := make(map[string]any, len(v))
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			out[f.Redact(key)] = f.redactValue(v[key], depth)
		}
		return out
	}
	return value
}

// Environment supplies only the mnemonics explicitly referenced by the skill.
func (f SecretFilter) Environment(source string) []string {
	var env []string
	for name, value := range f.team {
		key := mnemonicEnvName(name)
		if strings.Contains(source, key) {
			env = append(env, key+"="+value)
		}
	}
	slices.Sort(env)
	return env
}

func mnemonicEnvName(name string) string {
	return "FEDLITE_SECRET_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
}
