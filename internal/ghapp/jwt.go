package ghapp

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"time"
)

// b64url is the RFC 7515 base64url: unpadded, +/ swapped to -_.
func b64url(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}

// appJWT signs the App identity JWT the bash helper mints: header
// {"alg":"RS256","typ":"JWT"}, payload {"iss":APP_ID,"iat":now-60,
// "exp":now+540}, RS256-SHA256 over "header.payload". Any key-content
// problem maps to the script's openssl sign verdict — the readability
// gate already handled unreadable paths with the config-time message.
func (a *app) appJWT() (string, error) {
	key, err := a.loadKey()
	if err != nil {
		return "", fmt.Errorf("failed to sign JWT with %s", a.cfg.keyFile)
	}
	now := a.clock()
	iat := now.Add(-jwtBackdate).Unix()
	exp := now.Add(jwtLifetime).Unix()
	header := `{"alg":"RS256","typ":"JWT"}`
	payload := fmt.Sprintf(`{"iss":"%s","iat":%d,"exp":%d}`, a.cfg.appID, iat, exp)
	signingInput := b64url([]byte(header)) + "." + b64url([]byte(payload))
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil || len(sig) == 0 {
		return "", fmt.Errorf("failed to sign JWT with %s", a.cfg.keyFile)
	}
	return signingInput + "." + b64url(sig), nil
}

// clock resolves the run clock: the injected Options.Now or time.Now.
func (a *app) clock() time.Time {
	if a.o.Now != nil {
		return a.o.Now()
	}
	return time.Now()
}
