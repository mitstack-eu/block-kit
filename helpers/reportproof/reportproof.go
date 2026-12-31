// Package reportproof, an optional helper, signs a node report's exact body and checks that signature, so mitstack can tell a node's own report from one sent with a leaked report token, and signs the token a node opens its commit stream with.
package reportproof

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

const Header = "Mitstack-Report-Proof"

// Leeway is how far past its exp, or before its nbf, a proof still verifies, so clocks may drift.
const Leeway = time.Minute

const lifetime = 10 * time.Minute

// TokenRequestScript prints the proof of a body on a Kubernetes node, where the API server signs it and the node holds no key.
//
//go:embed scripts/token-request.sh
var TokenRequestScript string

// SignScript prints, with no Go on the host, what KeySet, Sign, SignKeySet and SignStream make for a host's own Ed25519 key.
//
//go:embed scripts/sign.sh
var SignScript string

func Audience(body []byte) string {
	return fmt.Sprintf("report-sha256:%x", sha256.Sum256(body))
}

// Sign returns the proof of body for platformOrigin, valid for ten minutes from now, for a node that holds its own key.
func Sign(key ed25519.PrivateKey, kid string, body []byte, platformOrigin string, now time.Time) string {
	return signClaims(key, kid, map[string]any{"aud": []string{platformOrigin, Audience(body)}, "iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(lifetime).Unix()})
}

const StreamAudience = "cluster-signals"

// SignStream returns the ten-minute token that opens subject's commit stream on platformOrigin, naming StreamAudience.
func SignStream(key ed25519.PrivateKey, kid, platformOrigin, subject string, now time.Time) string {
	return signClaims(key, kid, map[string]any{"aud": []string{platformOrigin, StreamAudience}, "sub": subject, "iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(lifetime).Unix()})
}

const keySetAudiencePrefix = "jwks-sha256:"

// KeySetAudience is the audience that binds a proof to keySet: the digest of its RFC 8785 form, which the kit writes of ASCII texts and whole numbers of up to 15 digits alone.
func KeySetAudience(keySet []byte) (string, error) {
	form, err := keySetForm(keySet)
	if err != nil {
		return "", fmt.Errorf("reportproof: %w", err)
	}
	return fmt.Sprintf("%s%x", keySetAudiencePrefix, sha256.Sum256(form)), nil
}

// SignKeySet returns the proof that the holder of key, which the platform already knows under kid, moves to keySet, valid for ten minutes from now.
func SignKeySet(key ed25519.PrivateKey, kid string, keySet []byte, platformOrigin string, now time.Time) (string, error) {
	bound, err := KeySetAudience(keySet)
	if err != nil {
		return "", err
	}
	return signClaims(key, kid, map[string]any{"aud": []string{platformOrigin, bound}, "iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(lifetime).Unix()}), nil
}

func keySetForm(keySet []byte) ([]byte, error) {
	reader := json.NewDecoder(bytes.NewReader(keySet))
	reader.UseNumber()
	var set any
	if err := reader.Decode(&set); err != nil {
		return nil, errors.New("the key set is not JSON")
	}
	if _, err := reader.Token(); err != io.EOF {
		return nil, errors.New("the key set is followed by more")
	}
	if !hasKnownForm(set) {
		return nil, errors.New("the key set holds a text beyond ASCII or a number that is not whole and of up to 15 digits")
	}
	var form bytes.Buffer
	writer := json.NewEncoder(&form)
	writer.SetEscapeHTML(false)
	if err := writer.Encode(set); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(form.Bytes(), []byte("\n")), nil
}

var wholeNumber = regexp.MustCompile(`^(0|-?[1-9][0-9]{0,14})$`)

// hasKnownForm is whether Go writes value as RFC 8785 does.
func hasKnownForm(value any) bool {
	switch value := value.(type) {
	case string:
		return isASCII(value)
	case json.Number:
		return wholeNumber.MatchString(value.String())
	case []any:
		return !slices.ContainsFunc(value, func(v any) bool { return !hasKnownForm(v) })
	case map[string]any:
		for name, member := range value {
			if !isASCII(name) || !hasKnownForm(member) {
				return false
			}
		}
	}
	return true
}

func isASCII(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r > unicode.MaxASCII })
}

// VerifyKeySet returns nil when a key of the pinned set signs proof for platformOrigin and the changed keySet at now, or an error with the platform's own text for why not.
func VerifyKeySet(proof string, keySet, pinned []byte, platformOrigin string, now time.Time) error {
	if proof == "" {
		return errors.New("it carries no jwksProof")
	}
	bound, err := KeySetAudience(keySet)
	if err != nil {
		return errors.New("the reported key set has no RFC 8785 form to bind a jwksProof to")
	}
	if _, _, err := publicKeys(pinned); err != nil {
		return errors.New("the published key set could not be read")
	}
	payload, err := verifiedPayload("jwksProof", proof, pinned)
	if err != nil {
		return errors.New("its jwksProof is not a token signed by a key in the published set")
	}
	var claims struct {
		Audience  audience `json:"aud"`
		ExpiresAt *int64   `json:"exp"`
		NotBefore *int64   `json:"nbf"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return errors.New("its jwksProof's claims could not be read")
	}
	switch {
	case !slices.Contains(claims.Audience, platformOrigin):
		return errors.New("its jwksProof does not name the platform's audience")
	case !slices.ContainsFunc(claims.Audience, func(a string) bool { return strings.HasPrefix(a, keySetAudiencePrefix) }):
		return errors.New("its jwksProof names no jwks-sha256: digest of a key set")
	case !slices.Contains(claims.Audience, bound):
		return errors.New("its jwksProof was minted for another key set")
	}
	return checkWindow("its jwksProof", claims.ExpiresAt, claims.NotBefore, now)
}

func signClaims(key ed25519.PrivateKey, kid string, claims map[string]any) string {
	input := segment(map[string]string{"alg": "EdDSA", "kid": kid, "typ": "JWT"}) + "." + segment(claims)
	return input + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(input)))
}

// KeySet is the key set a node that signs with Sign reports as its jwks member, holding key under kid.
func KeySet(kid string, key ed25519.PublicKey) []byte {
	set, _ := json.Marshal(map[string][]map[string]string{"keys": {{
		"kty": "OKP", "crv": "Ed25519", "use": "sig", "alg": "EdDSA", "kid": kid, "x": base64.RawURLEncoding.EncodeToString(key),
	}}})
	return set
}

// Verify returns nil when a key of keySet signs proof for platformOrigin and body at now, or an error saying why not.
func Verify(proof string, body, keySet []byte, platformOrigin string, now time.Time) error {
	payload, err := verifiedPayload("proof", proof, keySet)
	if err != nil {
		return err
	}
	var claims struct {
		Audience  audience `json:"aud"`
		ExpiresAt *int64   `json:"exp"`
		NotBefore *int64   `json:"nbf"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return errors.New("the proof's claims cannot be read")
	}
	switch {
	case !slices.Contains(claims.Audience, platformOrigin):
		return errors.New("the proof does not name the platform's audience")
	case !slices.Contains(claims.Audience, Audience(body)):
		return errors.New("the proof was minted for another body")
	}
	return checkTimes("proof", claims.ExpiresAt, claims.NotBefore, now)
}

// VerifySubject returns the subject of a token a key of keySet signed for audienceName, valid at now for ten minutes at most, or an error saying why not.
func VerifySubject(token string, keySet []byte, audienceName string, now time.Time) (string, error) {
	payload, err := verifiedPayload("token", token, keySet)
	if err != nil {
		return "", err
	}
	var claims struct {
		Audience  audience `json:"aud"`
		Subject   string   `json:"sub"`
		ExpiresAt *int64   `json:"exp"`
		NotBefore *int64   `json:"nbf"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", errors.New("the token's claims cannot be read")
	}
	if !slices.Contains(claims.Audience, audienceName) {
		return "", errors.New("the token does not name the audience")
	}
	if err := checkTimes("token", claims.ExpiresAt, claims.NotBefore, now); err != nil {
		return "", err
	}
	if claims.Subject == "" {
		return "", errors.New("the token names no subject")
	}
	return claims.Subject, nil
}

func checkTimes(what string, expiresAt, notBefore *int64, now time.Time) error {
	if err := checkWindow("the "+what, expiresAt, notBefore, now); err != nil {
		return err
	}
	if time.Unix(*expiresAt, 0).After(now.Add(lifetime + Leeway)) {
		return fmt.Errorf("the %s expires more than ten minutes from now", what)
	}
	return nil
}

func checkWindow(what string, expiresAt, notBefore *int64, now time.Time) error {
	switch {
	case expiresAt == nil:
		return fmt.Errorf("%s carries no expiry", what)
	case now.After(time.Unix(*expiresAt, 0).Add(Leeway)):
		return fmt.Errorf("%s has expired", what)
	case notBefore != nil && now.Before(time.Unix(*notBefore, 0).Add(-Leeway)):
		return fmt.Errorf("%s is not valid yet", what)
	}
	return nil
}

func verifiedPayload(what, jws string, keySet []byte) ([]byte, error) {
	parts := strings.Split(jws, ".")
	var header struct{ Alg, Kid string }
	if len(parts) != 3 || decodeSegment(parts[0], &header) != nil {
		return nil, fmt.Errorf("the %s is not a compact JWS", what)
	}
	keys, _, err := publicKeys(keySet)
	if err != nil {
		return nil, errors.New("the recorded key set cannot be read")
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	key, held := keys[header.Kid]
	if err != nil || !held || !verifies(header.Alg, key, []byte(parts[0]+"."+parts[1]), signature) {
		return nil, fmt.Errorf("the %s is not signed by a key in the recorded set", what)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("the %s's claims cannot be read", what)
	}
	return payload, nil
}

func verifies(alg string, key crypto.PublicKey, input, signature []byte) bool {
	switch key := key.(type) {
	case *rsa.PublicKey:
		digest := sha256.Sum256(input)
		return alg == "RS256" && rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) == nil
	case ed25519.PublicKey:
		return alg == "EdDSA" && ed25519.Verify(key, input, signature)
	}
	return false
}

// CheckKeySet returns why keySet holds no key or a key no signature could verify against, or nil when every key in it is usable.
func CheckKeySet(keySet []byte) error {
	keys, unusable, err := publicKeys(keySet)
	switch {
	case err != nil:
		return fmt.Errorf("the key set cannot be read: %w", err)
	case len(unusable) > 0:
		return fmt.Errorf("the key set's keys %q cannot be used", unusable)
	case len(keys) == 0:
		return errors.New("the key set holds no key")
	}
	return nil
}

// publicKeys returns each usable key of keySet by its kid, and the kids of the keys it cannot use.
func publicKeys(keySet []byte) (map[string]crypto.PublicKey, []string, error) {
	var set struct {
		Keys []struct{ Kty, Crv, Kid, N, E, X string } `json:"keys"`
	}
	if err := json.Unmarshal(keySet, &set); err != nil {
		return nil, nil, err
	}
	keys := map[string]crypto.PublicKey{}
	kids := map[string]bool{}
	var unusable []string
	for _, k := range set.Keys {
		if k.Kid == "" || kids[k.Kid] {
			return nil, nil, errors.New("a kid is empty or repeated")
		}
		kids[k.Kid] = true
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		x, errX := base64.RawURLEncoding.DecodeString(k.X)
		switch {
		case k.Kty == "RSA" && errN == nil && errE == nil && len(e) > 0 && len(e) <= 4:
			keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		case k.Kty == "OKP" && k.Crv == "Ed25519" && errX == nil && len(x) == ed25519.PublicKeySize:
			keys[k.Kid] = ed25519.PublicKey(x)
		default:
			unusable = append(unusable, k.Kid)
		}
	}
	return keys, unusable, nil
}

type audience []string

func (a *audience) UnmarshalJSON(raw []byte) error {
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		*a = []string{one}
		return nil
	}
	return json.Unmarshal(raw, (*[]string)(a))
}

func segment(v any) string {
	raw, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeSegment(s string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}
