package e2e

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"github.com/fxamacker/cbor/v2"

	"github.com/mantikafasi/ayar/internal/web"
)

// softKey is a minimal passkey authenticator (ES256, "none" attestation).
type softKey struct {
	priv   *ecdsa.PrivateKey
	id     []byte
	handle []byte
	count  uint32
}

var b64u = base64.RawURLEncoding

func rpHash(rpID string) []byte { h := sha256.Sum256([]byte(rpID)); return h[:] }

func (k *softKey) create(opts map[string]any, origin string) []byte {
	pk := opts["publicKey"].(map[string]any)
	rpID := pk["rp"].(map[string]any)["id"].(string)
	k.handle, _ = b64u.DecodeString(pk["user"].(map[string]any)["id"].(string))
	k.priv, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	k.id = make([]byte, 16)
	rand.Read(k.id)
	cd, _ := json.Marshal(map[string]any{"type": "webauthn.create", "challenge": pk["challenge"], "origin": origin, "crossOrigin": false})
	x, y := k.priv.PublicKey.X.FillBytes(make([]byte, 32)), k.priv.PublicKey.Y.FillBytes(make([]byte, 32))
	cose, _ := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
	var ad bytes.Buffer
	ad.Write(rpHash(rpID))
	ad.WriteByte(0x01 | 0x04 | 0x40) // user present, verified, attested data
	binary.Write(&ad, binary.BigEndian, uint32(0))
	ad.Write(make([]byte, 16)) // aaguid
	binary.Write(&ad, binary.BigEndian, uint16(len(k.id)))
	ad.Write(k.id)
	ad.Write(cose)
	att, _ := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": ad.Bytes()})
	out, _ := json.Marshal(map[string]any{"id": b64u.EncodeToString(k.id), "rawId": b64u.EncodeToString(k.id), "type": "public-key",
		"response": map[string]any{"clientDataJSON": b64u.EncodeToString(cd), "attestationObject": b64u.EncodeToString(att)}})
	return out
}

func (k *softKey) get(opts map[string]any, origin string) []byte {
	pk := opts["publicKey"].(map[string]any)
	cd, _ := json.Marshal(map[string]any{"type": "webauthn.get", "challenge": pk["challenge"], "origin": origin, "crossOrigin": false})
	k.count++
	var ad bytes.Buffer
	ad.Write(rpHash(pk["rpId"].(string)))
	ad.WriteByte(0x01 | 0x04)
	binary.Write(&ad, binary.BigEndian, k.count)
	cdh := sha256.Sum256(cd)
	digest := sha256.Sum256(append(ad.Bytes(), cdh[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, k.priv, digest[:])
	out, _ := json.Marshal(map[string]any{"id": b64u.EncodeToString(k.id), "rawId": b64u.EncodeToString(k.id), "type": "public-key",
		"response": map[string]any{"clientDataJSON": b64u.EncodeToString(cd), "authenticatorData": b64u.EncodeToString(ad.Bytes()),
			"signature": b64u.EncodeToString(sig), "userHandle": b64u.EncodeToString(k.handle)}})
	return out
}

// raw posts a body as is and decodes JSON.
func (e *env) raw(method, path string, body []byte, out any) int {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.ts.URL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if e.csrf != "" {
		req.Header.Set("X-CSRF-Token", e.csrf)
	}
	resp, err := e.ui.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if out != nil {
		json.Unmarshal(b, out)
	}
	if resp.StatusCode >= 300 {
		e.t.Logf("%s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return resp.StatusCode
}

func TestPasskeys(t *testing.T) {
	var origin string
	e := setupWith(t, func(s *web.Server, url string) {
		origin = strings.Replace(url, "127.0.0.1", "localhost", 1)
		s.PublicURL = origin
	})
	k := &softKey{}

	// Add a passkey while signed in.
	var opts map[string]any
	if code := e.raw("POST", "/ui/api/me/passkeys/begin", nil, &opts); code != 200 {
		t.Fatalf("begin: %d", code)
	}
	if rp := opts["publicKey"].(map[string]any)["rp"].(map[string]any)["id"]; rp != "localhost" {
		t.Fatalf("rp id %v", rp)
	}
	if code := e.raw("POST", "/ui/api/me/passkeys/finish?name=Laptop", k.create(opts, origin), nil); code != 201 {
		t.Fatalf("finish: %d", code)
	}
	var list []struct{ ID, Name string }
	e.call("GET", "/ui/api/me/passkeys", nil, &list)
	if len(list) != 1 || list[0].Name != "Laptop" {
		t.Fatalf("list: %+v", list)
	}

	// Sign in with it on a fresh browser, no username or password.
	jar, _ := cookiejar.New(nil)
	anon := *e
	anon.ui, anon.csrf = &http.Client{Jar: jar}, ""
	if code := anon.raw("POST", "/ui/api/passkey/begin", nil, &opts); code != 200 {
		t.Fatalf("login begin: %d", code)
	}
	var me struct{ User, CSRF string }
	if code := anon.raw("POST", "/ui/api/passkey/finish", k.get(opts, origin), &me); code != 200 || me.User != "manti" {
		t.Fatalf("login finish: %d %+v", code, me)
	}
	anon.csrf = me.CSRF
	if code := anon.call("GET", "/ui/api/apps", nil, nil); code != 200 {
		t.Fatalf("signed in by passkey: %d", code)
	}

	// A replayed answer (same challenge) is refused.
	anon2 := *e
	jar2, _ := cookiejar.New(nil)
	anon2.ui, anon2.csrf = &http.Client{Jar: jar2}, ""
	anon2.raw("POST", "/ui/api/passkey/begin", nil, &opts)
	answer := k.get(opts, origin)
	if code := anon2.raw("POST", "/ui/api/passkey/finish", answer, nil); code != 200 {
		t.Fatalf("second login: %d", code)
	}
	if code := anon2.raw("POST", "/ui/api/passkey/finish", answer, nil); code != 400 {
		t.Fatalf("replay: %d", code)
	}

	// Wrong origin is refused.
	anon2.raw("POST", "/ui/api/passkey/begin", nil, &opts)
	if code := anon2.raw("POST", "/ui/api/passkey/finish", k.get(opts, "https://evil.example"), nil); code != 401 {
		t.Fatalf("wrong origin: %d", code)
	}

	// Removing it stops it working.
	e.call("DELETE", "/ui/api/me/passkeys/"+list[0].ID, nil, nil)
	anon2.raw("POST", "/ui/api/passkey/begin", nil, &opts)
	if code := anon2.raw("POST", "/ui/api/passkey/finish", k.get(opts, origin), nil); code != 401 {
		t.Fatalf("after delete: %d", code)
	}
}
