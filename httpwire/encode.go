// Package httpwire holds what a relay needs on its Streamable HTTP upstream
// face (design §5): the standard request headers and the Mcp-Param-* headers
// derived from the body and the tools' x-mcp-header marks, the Base64
// sentinel encoding, the check of the marks, the Tracker that remembers the
// negotiated version and the marks, and the classification of upstream
// answers. The transfer itself — POST, SSE, sessions, OAuth — stays in the
// relay.
package httpwire

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"strconv"
	"strings"
)

const (
	sentinelPrefix = "=?base64?"
	sentinelSuffix = "?="
	maxSafeInteger = 1<<53 - 1
)

// headerSafe reports whether s can be sent as a plain header value: visible
// ASCII, space and tab only, no leading or trailing white space (spec
// streamable-http §Value Encoding).
func headerSafe(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\t' && (c < 0x20 || c > 0x7e) {
			return false
		}
	}
	if s != "" && (s[0] == ' ' || s[0] == '\t' || s[len(s)-1] == ' ' || s[len(s)-1] == '\t') {
		return false
	}
	return true
}

// EncodeValue returns s as a header value: unchanged when it is a plain,
// header-safe value, and otherwise — or when it looks like the sentinel —
// as =?base64?{Base64 of its UTF-8}?= (design §5.2).
func EncodeValue(s string) string {
	looksEncoded := strings.HasPrefix(s, sentinelPrefix) && strings.HasSuffix(s, sentinelSuffix)
	if headerSafe(s) && !looksEncoded {
		return s
	}
	return sentinelPrefix + base64.StdEncoding.EncodeToString([]byte(s)) + sentinelSuffix
}

// ErrUnmirrorable reports an argument value that cannot be mirrored into a
// header: an object, an array, a fraction, or an integer outside the
// JavaScript safe range.
var ErrUnmirrorable = errors.New("httpwire: the value cannot be mirrored into a header")

// ParamValue converts an argument value to its header string (design §5.2).
// present is false for null, which sends no header.
func ParamValue(v json.RawMessage) (s string, present bool, err error) {
	t := bytes.TrimSpace(v)
	if len(t) == 0 {
		return "", false, nil
	}
	switch {
	case t[0] == '"':
		if err := json.Unmarshal(t, &s); err != nil {
			return "", false, err
		}
		return s, true, nil
	case string(t) == "true" || string(t) == "false":
		return string(t), true, nil
	case string(t) == "null":
		return "", false, nil
	case t[0] == '-' || (t[0] >= '0' && t[0] <= '9'):
		if !json.Valid(t) { // big.Rat would also read 4/2 or 0x10
			return "", false, ErrUnmirrorable
		}
		if n, err := strconv.ParseInt(string(t), 10, 64); err == nil {
			if n > maxSafeInteger || n < -maxSafeInteger {
				return "", false, ErrUnmirrorable
			}
			return strconv.FormatInt(n, 10), true, nil
		}
		// Read the literal exactly: 42.0 and 1e3 are integers, 1.0000000000000000001
		// is not, however a float64 would round it. A huge exponent is refused
		// before big.Rat expands it.
		if len(t) > 64 || exponentTooLarge(string(t)) { // no safe integer needs a longer literal
			return "", false, ErrUnmirrorable
		}
		r, ok := new(big.Rat).SetString(string(t))
		if !ok || !r.IsInt() || r.Num().CmpAbs(big.NewInt(maxSafeInteger)) > 0 {
			return "", false, ErrUnmirrorable
		}
		return r.Num().String(), true, nil
	}
	return "", false, ErrUnmirrorable
}

// exponentTooLarge reports an exponent whose magnitude cannot give a value in
// the safe integer range (|exponent| > 400 is far beyond any such literal).
func exponentTooLarge(lit string) bool {
	i := strings.IndexAny(lit, "eE")
	if i < 0 {
		return false
	}
	exp, err := strconv.Atoi(strings.TrimPrefix(lit[i+1:], "+"))
	return err != nil || exp > 400 || exp < -400
}
