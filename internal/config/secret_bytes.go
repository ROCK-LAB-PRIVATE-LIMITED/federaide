package config

import (
	"bytes"
	"errors"
	"unicode/utf16"
	"unicode/utf8"
)

// SecretBytes decodes a JSON string into caller-owned memory without making an
// immutable plaintext string. QuoteSecret returns its matching JSON encoding.
type SecretBytes []byte

func (s *SecretBytes) UnmarshalJSON(raw []byte) error {
	clear(*s)
	*s = nil
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return errors.New("invalid secret encoding")
	}
	value := make([]byte, 0, len(raw)-2)
	raw = raw[1 : len(raw)-1]
	for len(raw) != 0 {
		c := raw[0]
		raw = raw[1:]
		if c != '\\' {
			value = append(value, c)
			continue
		}
		if len(raw) == 0 {
			clear(value)
			return errors.New("invalid secret escape")
		}
		c, raw = raw[0], raw[1:]
		switch c {
		case 'b':
			c = '\b'
		case 'f':
			c = '\f'
		case 'n':
			c = '\n'
		case 'r':
			c = '\r'
		case 't':
			c = '\t'
		case 'u':
			r, ok := secretHexRune(raw)
			if !ok {
				clear(value)
				return errors.New("invalid secret escape")
			}
			raw = raw[4:]
			if utf16.IsSurrogate(r) {
				next := utf8.RuneError
				if len(raw) >= 6 && raw[0] == '\\' && raw[1] == 'u' {
					if low, ok := secretHexRune(raw[2:]); ok {
						next = utf16.DecodeRune(r, low)
						if next != utf8.RuneError {
							raw = raw[6:]
						}
					}
				}
				r = next
			}
			value = utf8.AppendRune(value, r)
			continue
		case '"', '\\', '/':
		default:
			clear(value)
			return errors.New("invalid secret escape")
		}
		value = append(value, c)
	}
	*s = value
	return nil
}

func secretHexRune(raw []byte) (rune, bool) {
	if len(raw) < 4 {
		return 0, false
	}
	var n rune
	for _, b := range raw[:4] {
		n <<= 4
		switch {
		case b >= '0' && b <= '9':
			n += rune(b - '0')
		case b|32 >= 'a' && b|32 <= 'f':
			n += rune(b|32-'a') + 10
		default:
			return 0, false
		}
	}
	return n, true
}

func QuoteSecret(value []byte) []byte {
	if !utf8.Valid(value) {
		value = bytes.ToValidUTF8(value, []byte("\uFFFD"))
		defer clear(value)
	}
	const hex = "0123456789abcdef"
	size := len(value) + 2
	for _, c := range value {
		switch {
		case c < ' ':
			size += 5
		case c == '"' || c == '\\':
			size++
		}
	}
	out := make([]byte, 0, size)
	out = append(out, '"')
	for _, c := range value {
		switch {
		case c < ' ':
			out = append(out, '\\', 'u', '0', '0', hex[c>>4], hex[c&15])
		case c == '"' || c == '\\':
			out = append(out, '\\', c)
		default:
			out = append(out, c)
		}
	}
	return append(out, '"')
}
