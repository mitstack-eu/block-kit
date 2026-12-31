package reportproof_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/reportproof"
)

const platform = "https://api.test.local"

var body = []byte(`{"madeAt": "2026-10-30T06:00:00Z", "subscriptionResources": []}`)

func read(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// signed is a compact JWS of claims that key signs under header.
func signed(key ed25519.PrivateKey, header, claims map[string]any) string {
	encode := func(v any) string {
		raw, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	input := encode(header) + "." + encode(claims)
	return input + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(input)))
}

func TestVerify_AcceptsTheTokenAK3sAPIServerMintedForABodyAgainstTheKeySetItServes(t *testing.T) {
	var token struct{ Header, Payload, Signature string }
	if err := json.Unmarshal(read(t, "token-segments.json"), &token); err != nil {
		t.Fatal(err)
	}
	minted := time.Unix(1793341232, 0)

	err := reportproof.Verify(token.Header+"."+token.Payload+"."+token.Signature, read(t, "body.json"), read(t, "jwks.json"), platform, minted.Add(time.Minute))

	if err != nil {
		t.Fatalf("the RS256 token kubectl create token minted on rancher/k3s:v1.31.4-k3s1 is refused: %v", err)
	}
}

func TestSign_MakesAProofThatVerifiesAgainstTheKeySetOfItsKey(t *testing.T) {
	key := newKey(t)
	now := time.Now()

	err := reportproof.Verify(reportproof.Sign(key, "host-1", body, platform, now), body, reportproof.KeySet("host-1", key.Public().(ed25519.PublicKey)), platform, now)

	if err != nil {
		t.Fatalf("a proof Sign made is refused: %v", err)
	}
}

func TestVerify_RefusesAProofThatDoesNotSignThisBodyForThisPlatformNow(t *testing.T) {
	key, other := newKey(t), newKey(t)
	keySet := reportproof.KeySet("host-1", key.Public().(ed25519.PublicKey))
	now := time.Now()
	eddsa := map[string]any{"alg": "EdDSA", "kid": "host-1"}
	claims := func(exp, nbf time.Time, aud ...string) map[string]any {
		return map[string]any{"aud": aud, "exp": exp.Unix(), "nbf": nbf.Unix()}
	}
	valid := claims(now.Add(10*time.Minute), now, platform, reportproof.Audience(body))
	cases := []struct{ name, proof, want string }{
		{"not a JWS", "not.a-token", "is not a compact JWS"},
		{"signed by a key outside the set", reportproof.Sign(other, "host-1", body, platform, now), "is not signed by a key in the recorded set"},
		{"under a kid outside the set", reportproof.Sign(key, "host-2", body, platform, now), "is not signed by a key in the recorded set"},
		{"alg none", signed(key, map[string]any{"alg": "none", "kid": "host-1"}, valid), "is not signed by a key in the recorded set"},
		{"an alg that is not the key's", signed(key, map[string]any{"alg": "RS256", "kid": "host-1"}, valid), "is not signed by a key in the recorded set"},
		{"for another body", reportproof.Sign(key, "host-1", []byte(`{}`), platform, now), "was minted for another body"},
		{"for another platform", reportproof.Sign(key, "host-1", body, "https://elsewhere.example", now), "does not name the platform's audience"},
		{"expired", reportproof.Sign(key, "host-1", body, platform, now.Add(-time.Hour)), "has expired"},
		{"with no expiry", signed(key, eddsa, map[string]any{"aud": []string{platform, reportproof.Audience(body)}}), "carries no expiry"},
		{"not valid yet", signed(key, eddsa, claims(now.Add(time.Hour), now.Add(30*time.Minute), platform, reportproof.Audience(body))), "is not valid yet"},
		{"expiring past its ten minutes", signed(key, eddsa, claims(now.Add(time.Hour), now, platform, reportproof.Audience(body))), "expires more than ten minutes from now"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := reportproof.Verify(tc.proof, body, keySet, platform, now)

			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Verify answered %v, want an error saying the proof %s", err, tc.want)
			}
		})
	}
}

func TestVerify_RefusesEveryProofAgainstAKeySetWhoseKidIsEmptyOrRepeated(t *testing.T) {
	key := newKey(t)
	now := time.Now()
	jwk := func(kid string) string {
		return `{"kty": "OKP", "crv": "Ed25519", "kid": "` + kid + `", "x": "` + base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey)) + `"}`
	}
	cases := map[string]struct{ kid, keySet string }{
		"an empty kid":   {"", `{"keys": [` + jwk("") + `]}`},
		"a repeated kid": {"host-1", `{"keys": [` + jwk("host-1") + `, ` + jwk("host-1") + `]}`},
	}
	for name, tc := range cases {
		err := reportproof.Verify(reportproof.Sign(key, tc.kid, body, platform, now), body, []byte(tc.keySet), platform, now)

		if err == nil || !strings.Contains(err.Error(), "the recorded key set cannot be read") {
			t.Errorf("against a key set with %s Verify answered %v, want a refusal of the key set", name, err)
		}
	}
}

func TestVerify_AcceptsAProofWithinAMinuteOfItsExpiryOrStart(t *testing.T) {
	key := newKey(t)
	keySet := reportproof.KeySet("host-1", key.Public().(ed25519.PublicKey))
	now := time.Now()
	proof := reportproof.Sign(key, "host-1", body, platform, now)

	for _, at := range []time.Time{now.Add(-reportproof.Leeway + time.Second), now.Add(10*time.Minute + reportproof.Leeway - time.Second)} {
		if err := reportproof.Verify(proof, body, keySet, platform, at); err != nil {
			t.Errorf("at %s the proof is refused: %v", at.Sub(now), err)
		}
	}
}

func TestTokenRequestScript_AsksTheAPIServerForATokenNamingThePlatformsOriginAndTheBodysDigest(t *testing.T) {
	dir := t.TempDir()
	script, bodyFile := filepath.Join(dir, "token-request.sh"), filepath.Join(dir, "body.json")
	for name, content := range map[string]string{script: reportproof.TokenRequestScript, bodyFile: string(body),
		filepath.Join(dir, "kubectl"): "#!/usr/bin/env bash\necho \"kubectl $*\"\n"} {
		if err := os.WriteFile(name, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", script, bodyFile, platform+"/v1/cluster-reports", "mitstack-node", "mitstack-node-report")
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))

	out, err := cmd.CombinedOutput()

	want := fmt.Sprintf("kubectl create token mitstack-node-report -n mitstack-node --audience %s --audience %s --duration 10m\n", platform, reportproof.Audience(body))
	if err != nil || string(out) != want {
		t.Fatalf("the script ran %q (%v), want %q", out, err, want)
	}
}

func TestTokenRequestScript_RefusesAReportURLThatIsNotHTTPS(t *testing.T) {
	script := filepath.Join(t.TempDir(), "token-request.sh")
	if err := os.WriteFile(script, []byte(reportproof.TokenRequestScript), 0o755); err != nil {
		t.Fatal(err)
	}

	out, err := exec.Command("bash", script, "body.json", "http://api.test.local/v1/cluster-reports", "mitstack-node", "mitstack-node-report").CombinedOutput()

	if err == nil || !strings.Contains(string(out), "is not https") {
		t.Fatalf("the script answered %q (%v), want a refusal naming the URL as not https", out, err)
	}
}

const hostKid = "host-1"

func opensslKey(t *testing.T) (path string, key ed25519.PrivateKey) {
	t.Helper()
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Fatalf("the sign script needs openssl on PATH, as Ubuntu's base image has it: %v", err)
	}
	path = filepath.Join(t.TempDir(), "host.key")
	if out, err := exec.Command("openssl", "genpkey", "-algorithm", "ed25519", "-out", path).CombinedOutput(); err != nil {
		t.Fatalf("openssl genpkey: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		t.Fatalf("openssl wrote no PEM key:\n%s", raw)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatalf("reading openssl's key: %v", err)
	}
	return path, parsed.(ed25519.PrivateKey)
}

func runSignScript(t *testing.T, args ...string) (string, error) {
	t.Helper()
	script := filepath.Join(t.TempDir(), "sign.sh")
	if err := os.WriteFile(script, []byte(reportproof.SignScript), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("bash", append([]string{script}, args...)...).Output()
	return string(out), err
}

func TestSignScript_PrintsTheKeySetThatKeySetMakesForTheSameKey(t *testing.T) {
	keyPath, key := opensslKey(t)

	got, err := runSignScript(t, "keyset", keyPath, hostKid)

	if err != nil {
		t.Fatalf("sign.sh keyset: %v", err)
	}
	if want := string(reportproof.KeySet(hostKid, key.Public().(ed25519.PublicKey))); got != want {
		t.Errorf("sign.sh keyset printed\n%s\nwant what KeySet makes:\n%s", got, want)
	}
}

func TestSignScript_PrintsTheProofThatSignMakesAndVerifyAccepts(t *testing.T) {
	keyPath, key := opensslKey(t)
	bodyPath := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(bodyPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)

	got, err := runSignScript(t, "proof", keyPath, hostKid, platform, bodyPath, strconv.FormatInt(now.Unix(), 10))

	if err != nil {
		t.Fatalf("sign.sh proof: %v", err)
	}
	if want := reportproof.Sign(key, hostKid, body, platform, now); got != want {
		t.Errorf("sign.sh proof printed\n%s\nwant what Sign makes:\n%s", got, want)
	}
	keySet := reportproof.KeySet(hostKid, key.Public().(ed25519.PublicKey))
	if err := reportproof.Verify(strings.TrimSpace(got), body, keySet, platform, now); err != nil {
		t.Errorf("Verify refused the script's proof: %v", err)
	}
}

func TestSignStreamAndSignScript_MakeOneTenMinuteTokenNamingThePlatformTheStreamAndTheSubject(t *testing.T) {
	keyPath, key := opensslKey(t)
	now := time.Now().Truncate(time.Second)
	want := signed(key, map[string]any{"alg": "EdDSA", "kid": hostKid, "typ": "JWT"}, map[string]any{"aud": []string{platform, reportproof.StreamAudience},
		"sub": "sub_host0123456789", "iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(10 * time.Minute).Unix()})

	fromGo := reportproof.SignStream(key, hostKid, platform, "sub_host0123456789", now)
	fromScript, err := runSignScript(t, "stream", keyPath, hostKid, platform, "sub_host0123456789", strconv.FormatInt(now.Unix(), 10))

	if fromGo != want || fromScript != want || err != nil {
		t.Errorf("SignStream made\n%s\nand sign.sh stream printed\n%s (%v)\nwant\n%s", fromGo, fromScript, err, want)
	}
}

func TestSignScript_RefusesAnArgumentItCannotSignAsSignWould(t *testing.T) {
	keyPath, _ := opensslKey(t)
	bodyPath := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(bodyPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"a kid carrying a quote", []string{"keyset", keyPath, `host"1`}},
		{"a proof kid carrying a quote", []string{"proof", keyPath, `host"1`, platform, bodyPath, "1793400000"}},
		{"an origin that is not https", []string{"proof", keyPath, hostKid, "http://api.test.local", bodyPath, "1793400000"}},
		{"an origin carrying a quote", []string{"proof", keyPath, hostKid, `https://api.test.local"`, bodyPath, "1793400000"}},
		{"a time that is not a whole number", []string{"proof", keyPath, hostKid, platform, bodyPath, "now"}},
		{"a time written with a leading zero", []string{"proof", keyPath, hostKid, platform, bodyPath, "0100"}},
		{"a time past what Sign's int64 holds", []string{"proof", keyPath, hostKid, platform, bodyPath, "99999999999999999999"}},
		{"a stream subject carrying a quote", []string{"stream", keyPath, hostKid, platform, `sub_"1`, "1793400000"}},
		{"a stream origin that is not https", []string{"stream", keyPath, hostKid, "http://api.test.local", "sub_1", "1793400000"}},
		{"a stream time that is not a whole number", []string{"stream", keyPath, hostKid, platform, "sub_1", "now"}},
		{"a key set proof of a file that is not there", []string{"keyset-proof", keyPath, hostKid, platform, bodyPath + ".none", "1793400000"}},
		{"a stream with no subject", []string{"stream", keyPath, hostKid, platform, "1793400000"}},
		{"an unknown mode", []string{"verify", keyPath, hostKid}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if out, err := runSignScript(t, tc.args...); err == nil {
				t.Errorf("sign.sh %s printed %q with no error; want a refusal", strings.Join(tc.args, " "), out)
			}
		})
	}
}

func TestSignScript_FailsAndPrintsNoTokenWhenOpensslCannotSign(t *testing.T) {
	keyPath, _ := opensslKey(t)
	bodyPath := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(bodyPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	real, err := exec.LookPath("openssl")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	failing := "#!/bin/sh\n[ \"$1\" = pkeyutl ] && exit 1\nexec " + real + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "openssl"), []byte(failing), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	for _, args := range [][]string{
		{"proof", keyPath, hostKid, platform, bodyPath, "1793400000"},
		{"stream", keyPath, hostKid, platform, "sub_host0123456789", "1793400000"},
	} {
		out, err := runSignScript(t, args...)

		if err == nil || len(out) > 0 {
			t.Errorf("sign.sh %s with a failing openssl signer printed %q, error %v; want no token and an error", args[0], out, err)
		}
	}
}

func TestSignScript_RefusesAKeyThatIsNotEd25519(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "x25519.key")
	if out, err := exec.Command("openssl", "genpkey", "-algorithm", "x25519", "-out", keyPath).CombinedOutput(); err != nil {
		t.Fatalf("openssl genpkey: %v\n%s", err, out)
	}
	bodyPath := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(bodyPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"keyset", keyPath, hostKid}, {"proof", keyPath, hostKid, platform, bodyPath, "1793400000"}} {
		if out, err := runSignScript(t, args...); err == nil {
			t.Errorf("sign.sh %s printed %q with no error; want a refusal", args[0], out)
		}
	}
}

const guardAudience = "egress-guard.example"

func TestVerifySubject_ReturnsTheSubjectOfATenMinuteTokenSignedForTheAudience(t *testing.T) {
	key := newKey(t)
	now := time.Now()
	token := signed(key, map[string]any{"alg": "EdDSA", "kid": hostKid}, map[string]any{"aud": []string{guardAudience},
		"sub": "system:serviceaccount:copies:copy-one", "iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(10 * time.Minute).Unix()})

	subject, err := reportproof.VerifySubject(token, reportproof.KeySet(hostKid, key.Public().(ed25519.PublicKey)), guardAudience, now)

	if err != nil || subject != "system:serviceaccount:copies:copy-one" {
		t.Fatalf("VerifySubject = %q, %v; want the token's subject and no error", subject, err)
	}
}

func TestVerifySubject_RefusesATokenThatIsNotSignedForTheAudienceNowOrNamesNoSubject(t *testing.T) {
	key, other := newKey(t), newKey(t)
	keySet := reportproof.KeySet(hostKid, key.Public().(ed25519.PublicKey))
	now := time.Now()
	eddsa := map[string]any{"alg": "EdDSA", "kid": hostKid}
	claims := func(aud, sub string, exp time.Time) map[string]any {
		return map[string]any{"aud": []string{aud}, "sub": sub, "nbf": now.Unix(), "exp": exp.Unix()}
	}
	cases := []struct{ name, token, want string }{
		{"signed by a key outside the set", signed(other, eddsa, claims(guardAudience, "copy", now.Add(10*time.Minute))), "is not signed by a key in the recorded set"},
		{"for another audience", signed(key, eddsa, claims(platform, "copy", now.Add(10*time.Minute))), "does not name the audience"},
		{"expired", signed(key, eddsa, claims(guardAudience, "copy", now.Add(-time.Hour))), "has expired"},
		{"expiring past its ten minutes", signed(key, eddsa, claims(guardAudience, "copy", now.Add(time.Hour))), "expires more than ten minutes from now"},
		{"naming no subject", signed(key, eddsa, claims(guardAudience, "", now.Add(10*time.Minute))), "names no subject"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			subject, err := reportproof.VerifySubject(tc.token, keySet, guardAudience, now)

			if err == nil || !strings.Contains(err.Error(), tc.want) || subject != "" {
				t.Fatalf("VerifySubject = %q, %v; want no subject and an error saying the token %s", subject, err, tc.want)
			}
		})
	}
}

func TestKeySetAudience_BindsTheRFC8785FormOfASetAndRefusesOneItCannotPutInThatForm(t *testing.T) {
	spaced := `{ "keys" : [ {"kty":"OKP", "crv":"Ed25519","kid":"host-1","x":"11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo","n":1,"ok":true,"none":null} ] }`

	got, err := reportproof.KeySetAudience([]byte(spaced))

	if want := "jwks-sha256:4014151b62473146a749c68e0598432e75dd3cc071ab756d16d460c18df24b29"; got != want || err != nil {
		t.Errorf("KeySetAudience(%s) = %q, %v; want %q, the SHA-256 of the set without spaces and with its members in order", spaced, got, err, want)
	}
	for _, unbound := range []string{`{"keys":[{"kid":"é"}]}`, `{"n":1.50}`, `{"n":1e3}`, `{} {}`, `{`} {
		if got, err := reportproof.KeySetAudience([]byte(unbound)); err == nil {
			t.Errorf("KeySetAudience(%s) = %q; want an error, since the kit does not write its RFC 8785 form", unbound, got)
		}
	}
}

func TestSignKeySetAndSignScript_MakeOneProofOfANewKeySetThatOnlyThatSetAndTheOldKeyVerify(t *testing.T) {
	keyPath, old := opensslKey(t)
	pinned := reportproof.KeySet(hostKid, old.Public().(ed25519.PublicKey))
	next, another := reportproof.KeySet("host-2", newKey(t).Public().(ed25519.PublicKey)), reportproof.KeySet("host-3", newKey(t).Public().(ed25519.PublicKey))
	setPath := filepath.Join(t.TempDir(), "key-set.json")
	if err := os.WriteFile(setPath, next, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)

	proof, err := reportproof.SignKeySet(old, hostKid, next, platform, now)
	fromScript, scriptErr := runSignScript(t, "keyset-proof", keyPath, hostKid, platform, setPath, strconv.FormatInt(now.Unix(), 10))

	if err != nil || scriptErr != nil || fromScript != proof {
		t.Fatalf("SignKeySet made\n%s (%v)\nand sign.sh keyset-proof printed\n%s (%v); want one proof", proof, err, fromScript, scriptErr)
	}
	for _, tc := range []struct {
		name, proof    string
		keySet, pinned []byte
		origin         string
		at             time.Time
		want           string
	}{
		{"the set it was made for", proof, next, pinned, platform, now, ""},
		{"another set", proof, another, pinned, platform, now, "its jwksProof was minted for another key set"},
		{"a pinned set without its key", proof, next, another, platform, now, "its jwksProof is not a token signed by a key in the published set"},
		{"another platform", proof, next, pinned, "https://elsewhere.example", now, "its jwksProof does not name the platform's audience"},
		{"a proof of a report body", reportproof.Sign(old, hostKid, body, platform, now), next, pinned, platform, now, "its jwksProof names no jwks-sha256: digest of a key set"},
		{"an hour later", proof, next, pinned, platform, now.Add(time.Hour), "its jwksProof has expired"},
		{"an hour earlier", proof, next, pinned, platform, now.Add(-time.Hour), "its jwksProof is not valid yet"},
		{"no proof", "", next, pinned, platform, now, "it carries no jwksProof"},
		{"a set with no RFC 8785 form", proof, []byte(`{"n":1.50}`), pinned, platform, now, "the reported key set has no RFC 8785 form to bind a jwksProof to"},
	} {
		if err := reportproof.VerifyKeySet(tc.proof, tc.keySet, tc.pinned, tc.origin, tc.at); (err == nil) != (tc.want == "") || err != nil && err.Error() != tc.want {
			t.Errorf("%s: VerifyKeySet = %v; want %q", tc.name, err, tc.want)
		}
	}
}

func TestCheckKeySet_NamesAKeySetNoSignatureCouldVerifyAgainst(t *testing.T) {
	key := newKey(t).Public().(ed25519.PublicKey)
	for keySet, want := range map[string]string{
		string(reportproof.KeySet(hostKid, key)):           "",
		`{"keys": []}`:                                     "holds no key",
		`{"keys": [{"kty": "RSA", "kid": "no-exponent"}]}`: `["no-exponent"] cannot be used`,
		`not json`: "cannot be read",
	} {
		if err := reportproof.CheckKeySet([]byte(keySet)); (err == nil) != (want == "") || !strings.Contains(fmt.Sprint(err), want) {
			t.Errorf("CheckKeySet(%s) = %v; want an error holding %q, or none when that is empty", keySet, err, want)
		}
	}
}
