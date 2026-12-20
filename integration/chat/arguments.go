package chat

import (
	"bytes"
	"encoding/json"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
)

// Validate before decoding into maps, which would silently merge repeated keys.
func validArguments(data []byte) bool {
	if !utf8.Valid(data) || !json.Valid(data) || !pairedEscapes(data) {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return uniqueKeys(decoder)
}

func uniqueKeys(decoder *json.Decoder) bool {
	token, err := decoder.Token()
	if err != nil {
		return false
	}
	delimiter, container := token.(json.Delim)
	if !container {
		return true
	}
	seen := make(map[string]bool)
	for decoder.More() {
		if delimiter == '{' {
			key, keyErr := decoder.Token()
			name, ok := key.(string)
			if keyErr != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
		}
		if !uniqueKeys(decoder) {
			return false
		}
	}
	_, err = decoder.Token()
	return err == nil
}

// [json.Valid] has checked the syntax and length of every escape. Check pairs
// before Decoder replaces unmatched surrogate code units with U+FFFD.
func pairedEscapes(data []byte) bool {
	const width = len(`\u0000`)
	for {
		i := bytes.IndexByte(data, '\\')
		if i < 0 {
			return true
		}
		data = data[i:]
		if data[1] != 'u' {
			data = data[2:]
			continue
		}
		first := escapeRune(data[:width])
		data = data[width:]
		if !utf16.IsSurrogate(first) {
			continue
		}
		if len(data) < width || data[0] != '\\' || data[1] != 'u' ||
			utf16.DecodeRune(first, escapeRune(data[:width])) == utf8.RuneError {
			return false
		}
		data = data[width:]
	}
}

func escapeRune(escape []byte) rune {
	const base, bits = 16, 16
	code, _ := strconv.ParseUint(string(escape[2:]), base, bits)
	return rune(code)
}
