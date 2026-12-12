// Package amo is a client for the signing parts of the addons.mozilla.org API v5.
// See https://mozilla.github.io/addons-server/topics/api/index.html.
package amo

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"time"
)

// jwtLifetime is how long a token is valid; AMO accepts at most 5 minutes.
const jwtLifetime = 5 * time.Minute

// Token makes a JWT for the AMO API, signed with HMAC-SHA256 using the API secret.
func Token(apiKey, apiSecret string, now time.Time) (string, error) {
	jti := make([]byte, 16)
	if _, err := rand.Read(jti); err != nil {
		return "", err
	}
	header, err := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(map[string]any{
		"iss": apiKey,
		"jti": hex.EncodeToString(jti),
		"iat": now.Unix(),
		"exp": now.Add(jwtLifetime).Unix(),
	})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signed := enc.EncodeToString(header) + "." + enc.EncodeToString(claims)
	mac := hmac.New(sha256.New, []byte(apiSecret))
	mac.Write([]byte(signed))
	return signed + "." + enc.EncodeToString(mac.Sum(nil)), nil
}
