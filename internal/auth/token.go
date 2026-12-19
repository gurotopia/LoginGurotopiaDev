// Package auth contains the token format and login-attempt tracking used by
// the login endpoints. The token format is protocol-compatible with
// LoginGurotopia and Gurotopia's include/action/protocol.cpp parser.
package auth

import (
	"encoding/base64"
	"net/url"
	"strings"
)

// EncodeBase64 matches Buffer.from(value).toString('base64').
func EncodeBase64(value string) string {
	return base64.StdEncoding.EncodeToString([]byte(value))
}

// DecodeBase64Lenient decodes base64 the way Node's Buffer.from(str, 'base64')
// does: whitespace is ignored and missing padding is tolerated.
func DecodeBase64Lenient(value string) string {
	cleaned := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		}
		return r
	}, value)
	if cleaned == "" {
		return ""
	}
	// URL-safe alphabet is accepted too, just in case a proxy rewrites it.
	cleaned = strings.NewReplacer("-", "+", "_", "/").Replace(cleaned)
	if pad := len(cleaned) % 4; pad != 0 {
		cleaned += strings.Repeat("=", 4-pad)
	}
	if decoded, err := base64.StdEncoding.DecodeString(cleaned); err == nil {
		return string(decoded)
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(cleaned, "=")); err == nil {
		return string(decoded)
	}
	// Last resort: decode as much as possible, like Buffer.from does.
	decoded, _ := base64.StdEncoding.DecodeString(strings.TrimRight(cleaned, "="))
	return string(decoded)
}

// BuildLoginToken returns base64("_token=...&growId=...&password=...&reg=0").
func BuildLoginToken(token, growID, password string) string {
	return EncodeBase64("_token=" + token + "&growId=" + growID + "&password=" + password + "&reg=0")
}

// BuildRegisterToken returns base64("_token=...&growId=...&password=...&reg=1").
// The email field is intentionally not part of the token, matching the
// current LoginGurotopia implementation.
func BuildRegisterToken(token, growID, password string) string {
	return EncodeBase64("_token=" + token + "&growId=" + growID + "&password=" + password + "&reg=1")
}

// RefreshToken rewrites the _token field of a decoded refresh token using the
// new clientData. If the decoded token has no _token field it is left intact.
// It mirrors: decoded.replace(/(_token=)[^&]*/, `$1${base64(clientData)}`).
func RefreshToken(decoded, clientData string) string {
	const marker = "_token="
	idx := strings.Index(decoded, marker)
	if idx < 0 {
		return decoded
	}
	start := idx + len(marker)
	end := start
	for end < len(decoded) && decoded[end] != '&' {
		end++
	}
	return decoded[:start] + EncodeBase64(clientData) + decoded[end:]
}

// StripLoginReg removes the first "&reg=0" marker from a decoded token,
// mirroring the Node implementation for non-registration tokens.
func StripLoginReg(decoded string) string {
	return strings.Replace(decoded, "&reg=0", "", 1)
}

// StripRegisterReg removes the first "&reg=1" marker from a decoded token. It
// is used when a completed registration token is handed back to the client as
// a regular login token.
func StripRegisterReg(decoded string) string {
	return strings.Replace(decoded, "&reg=1", "", 1)
}

// TokenParams parses a decoded token into key/value pairs.
func TokenParams(decoded string) url.Values {
	values, err := url.ParseQuery(decoded)
	if err != nil {
		// url.ParseQuery returns the values parsed so far together with the
		// error; keep them to stay as forgiving as URLSearchParams.
		return values
	}
	return values
}
