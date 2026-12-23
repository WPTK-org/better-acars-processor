package signin

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/url"
	"slices"
	"strings"
	"time"
)

// How far the service's clock may differ from this machine's.
const clockSkew = 5 * time.Minute

type discovery struct {
	Keys       string `json:"jwks_uri"`
	Revocation string `json:"revocation_endpoint"`
}

// discover reads OpenAI's configuration. The addresses in it must be on the
// same server.
func (m *Manager) discover(ctx context.Context) (discovery, error) {
	var d discovery
	if err := m.get(ctx, m.Endpoints.ChatGPTDiscovery, "", &d); err != nil {
		return d, err
	}
	base, err := url.Parse(m.Endpoints.ChatGPTDiscovery)
	if err != nil {
		return d, errors.New("bad sign-in address")
	}
	for _, address := range []string{d.Keys, d.Revocation} {
		u, err := url.Parse(address)
		if err != nil || u.Scheme != base.Scheme || u.Host != base.Host {
			return d, errors.New("the service's configuration names an address elsewhere")
		}
	}
	return d, nil
}

type identity struct {
	Subject string `json:"sub"`
	Email   string `json:"email"`
}

var errIDToken = errors.New("the reply's ID token does not check out")

// identity checks the ID token's signature (RS256), issuer, audience, expiry and
// nonce, and says who it names.
func (m *Manager) identity(ctx context.Context, token, clientID, nonce string) (identity, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return identity{}, errIDToken
	}
	var header struct {
		Algorithm string `json:"alg"`
		KeyID     string `json:"kid"`
	}
	var claims struct {
		identity
		Issuer   string          `json:"iss"`
		Audience json.RawMessage `json:"aud"`
		Expiry   float64         `json:"exp"`
		Nonce    string          `json:"nonce"`
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !decodePart(parts[0], &header) || !decodePart(parts[1], &claims) || header.Algorithm != "RS256" {
		return identity{}, errIDToken
	}
	d, err := m.discover(ctx)
	if err != nil {
		return identity{}, err
	}
	var set struct {
		Keys []struct {
			Type     string `json:"kty"`
			ID       string `json:"kid"`
			Modulus  string `json:"n"`
			Exponent string `json:"e"`
		} `json:"keys"`
	}
	if err := m.get(ctx, d.Keys, "", &set); err != nil {
		return identity{}, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	signed := false
	for _, k := range set.Keys {
		if k.Type != "RSA" || k.ID != header.KeyID {
			continue
		}
		n, errN := base64.RawURLEncoding.DecodeString(k.Modulus)
		e, errE := base64.RawURLEncoding.DecodeString(k.Exponent)
		if errN != nil || errE != nil || len(e) > 4 {
			continue
		}
		key := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		signed = signed || rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) == nil
	}
	// One audience, or a list of them.
	var audiences []string
	var one string
	if json.Unmarshal(claims.Audience, &one) == nil {
		audiences = []string{one}
	} else {
		_ = json.Unmarshal(claims.Audience, &audiences)
	}
	switch {
	case !signed,
		claims.Issuer != m.Endpoints.ChatGPTIssuer,
		!slices.Contains(audiences, clientID),
		time.Now().Add(-clockSkew).After(time.Unix(int64(claims.Expiry), 0)),
		claims.Nonce != nonce,
		claims.Subject == "":
		return identity{}, errIDToken
	}
	return claims.identity, nil
}

func decodePart(part string, out any) bool {
	raw, err := base64.RawURLEncoding.DecodeString(part)
	return err == nil && json.Unmarshal(raw, out) == nil
}
