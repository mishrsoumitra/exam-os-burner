// Package standin imitates the three outside services on this computer for the
// demo and the tests: Google sign-in, AWS STS and S3. It checks PKCE, token
// signatures, the list of people, AWS request signatures and session expiry,
// so a mistake in the app shows up here. It is not proof that the real services
// accept the app.
package standin

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"examburner/internal/config"
)

type User struct{ Sub, Email, HD string }

type grant struct {
	user                       User
	challenge, nonce, redirect string
}

type access struct {
	secret, token string
	until         time.Time
}

type Server struct {
	*httptest.Server
	Users   []User
	Allowed map[string]bool // account numbers in the role's trust policy

	Mu      sync.Mutex
	Objects map[string][]byte
	Cut     int // drop the next Cut downloads halfway
	Gets    int

	key   *rsa.PrivateKey
	codes map[string]grant
	keys  map[string]access
	cfg   config.Config
}

func random() string { b := make([]byte, 20); rand.Read(b); return hex.EncodeToString(b) }

func New() *Server {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	s := &Server{Objects: map[string][]byte{}, key: k, codes: map[string]grant{}, keys: map[string]access{}, Allowed: map[string]bool{"100000000000000000001": true},
		Users: []User{{"100000000000000000001", "asha@example.org", "example.org"}, {"100000000000000000002", "ravi@example.org", "example.org"}, {"100000000000000000003", "someone@gmail.example", ""}}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"issuer": s.URL, "authorization_endpoint": s.URL + "/authorize", "token_endpoint": s.URL + "/token"})
	})
	mux.HandleFunc("GET /authorize", s.authorize)
	mux.HandleFunc("POST /token", s.tokenEndpoint)
	mux.HandleFunc("POST /{$}", s.sts)
	mux.HandleFunc("GET /{bucket}/{key...}", s.s3)
	s.Server = httptest.NewServer(mux)
	s.cfg = config.Config{ClientID: "demo.apps.example", ClientSecret: "demo-secret", Domain: "example.org", Region: "ap-south-1",
		RoleARN: "arn:aws:iam::000000000000:role/exam-burner", Bucket: "exam-images", Issuer: s.URL, AWSEndpoint: s.URL}
	return s
}

// Config points an app at this server.
func (s *Server) Config(keys ...string) *config.Config { c := s.cfg; c.Keys = keys; return &c }

func (s *Server) Put(key string, b []byte) { s.Mu.Lock(); s.Objects[key] = b; s.Mu.Unlock() }

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	u, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || q.Get("client_id") != s.cfg.ClientID || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" {
		http.Error(w, "invalid_request", 400)
		return
	}
	if pick := q.Get("pick"); pick != "" {
		for _, usr := range s.Users {
			if usr.Sub == pick {
				c := random()
				s.Mu.Lock()
				s.codes[c] = grant{usr, q.Get("code_challenge"), q.Get("nonce"), q.Get("redirect_uri")}
				s.Mu.Unlock()
				u.RawQuery = url.Values{"code": {c}, "state": {q.Get("state")}}.Encode()
				http.Redirect(w, r, u.String(), http.StatusFound)
				return
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<!doctype html><title>Stand-in sign-in</title><body style="font:16px/1.6 system-ui;max-width:520px;margin:60px auto"><h1 style="font-size:22px">Stand-in for the Google sign-in</h1><p>This demo page runs on your own computer. Choose who you are:</p>`)
	for _, usr := range s.Users {
		note := "not on the list"
		if s.Allowed[usr.Sub] {
			note = "on the list"
		}
		if usr.HD == "" {
			note = "not a work account"
		}
		fmt.Fprintf(w, `<p><a href="/authorize?%s&amp;pick=%s">%s</a> (%s)</p>`, html.EscapeString(r.URL.RawQuery), usr.Sub, html.EscapeString(usr.Email), note)
	}
}

func (s *Server) tokenEndpoint(w http.ResponseWriter, r *http.Request) {
	s.Mu.Lock()
	g, ok := s.codes[r.FormValue("code")]
	delete(s.codes, r.FormValue("code"))
	s.Mu.Unlock()
	h := sha256.Sum256([]byte(r.FormValue("code_verifier")))
	if !ok || base64.RawURLEncoding.EncodeToString(h[:]) != g.challenge || r.FormValue("redirect_uri") != g.redirect || r.FormValue("client_id") != s.cfg.ClientID || r.FormValue("client_secret") != s.cfg.ClientSecret {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":"invalid_grant"}`)
		return
	}
	json.NewEncoder(w).Encode(map[string]string{"id_token": s.jwt(g.user, g.nonce)})
}

func (s *Server) jwt(u User, nonce string) string {
	e := base64.RawURLEncoding
	c := map[string]any{"iss": s.URL, "aud": s.cfg.ClientID, "azp": s.cfg.ClientID, "sub": u.Sub, "email": u.Email, "email_verified": true, "nonce": nonce, "exp": time.Now().Add(time.Hour).Unix()}
	if u.HD != "" {
		c["hd"] = u.HD
	}
	b, _ := json.Marshal(c)
	m := e.EncodeToString([]byte(`{"alg":"RS256"}`)) + "." + e.EncodeToString(b)
	d := sha256.Sum256([]byte(m))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, d[:])
	return m + "." + e.EncodeToString(sig)
}

func (s *Server) sts(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/xml")
	fail := func(code string) {
		w.WriteHeader(map[bool]int{true: 403, false: 400}[code == "AccessDenied"])
		fmt.Fprintf(w, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>%s</Code><Message>refused</Message></Error></ErrorResponse>`, code)
	}
	e := base64.RawURLEncoding
	p := strings.Split(r.FormValue("WebIdentityToken"), ".")
	if r.FormValue("Action") != "AssumeRoleWithWebIdentity" || len(p) != 3 {
		fail("InvalidIdentityToken")
		return
	}
	d := sha256.Sum256([]byte(p[0] + "." + p[1]))
	sig, _ := e.DecodeString(p[2])
	body, _ := e.DecodeString(p[1])
	var c struct {
		Aud, Sub string
		Exp      int64
	}
	json.Unmarshal(body, &c)
	if rsa.VerifyPKCS1v15(&s.key.PublicKey, crypto.SHA256, d[:], sig) != nil || c.Exp < time.Now().Unix() {
		fail("InvalidIdentityToken")
		return
	}
	if r.FormValue("RoleArn") != s.cfg.RoleARN || c.Aud != s.cfg.ClientID || !s.Allowed[c.Sub] {
		fail("AccessDenied")
		return
	}
	id, a := "ASIA"+strings.ToUpper(random()[:16]), access{random(), random(), time.Now().Add(time.Hour)}
	s.Mu.Lock()
	s.keys[id] = a
	s.Mu.Unlock()
	fmt.Fprintf(w, `<AssumeRoleWithWebIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleWithWebIdentityResult><Credentials><AccessKeyId>%s</AccessKeyId><SecretAccessKey>%s</SecretAccessKey><SessionToken>%s</SessionToken><Expiration>%s</Expiration></Credentials></AssumeRoleWithWebIdentityResult></AssumeRoleWithWebIdentityResponse>`,
		id, a.secret, a.token, a.until.UTC().Format(time.RFC3339))
}

// signed repeats the AWS signature with the secret that was handed out.
func (s *Server) signed(r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	_, rest, _ := strings.Cut(auth, "Credential=")
	id, _, _ := strings.Cut(rest, "/")
	s.Mu.Lock()
	a, ok := s.keys[id]
	s.Mu.Unlock()
	if !ok || time.Now().After(a.until) || r.Header.Get("X-Amz-Security-Token") != a.token {
		return false
	}
	t, err := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
	if err != nil || time.Since(t).Abs() > 15*time.Minute {
		return false
	}
	c, _ := http.NewRequest(r.Method, s.URL+r.URL.RequestURI(), nil)
	_, rest, _ = strings.Cut(auth, "SignedHeaders=")
	names, _, _ := strings.Cut(rest, ",")
	for _, n := range strings.Split(names, ";") {
		if n != "host" {
			c.Header[http.CanonicalHeaderKey(n)] = r.Header.Values(n)
		}
	}
	err = v4.NewSigner().SignHTTP(context.Background(), aws.Credentials{AccessKeyID: id, SecretAccessKey: a.secret, SessionToken: a.token}, c,
		r.Header.Get("X-Amz-Content-Sha256"), "s3", s.cfg.Region, t, func(o *v4.SignerOptions) { o.DisableURIPathEscaping = true })
	return err == nil && c.Header.Get("Authorization") == auth
}

func (s *Server) s3(w http.ResponseWriter, r *http.Request) {
	if !s.signed(r) {
		w.WriteHeader(403)
		fmt.Fprint(w, `<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
		return
	}
	s.Mu.Lock()
	b, ok := s.Objects[r.PathValue("key")]
	s.Gets++
	cut := ok && len(b) > 1<<20 && s.Cut > 0
	if cut {
		s.Cut--
	}
	s.Mu.Unlock()
	if !ok || r.PathValue("bucket") != s.cfg.Bucket {
		w.WriteHeader(404)
		fmt.Fprint(w, `<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>`)
		return
	}
	if cut {
		w = &cutter{ResponseWriter: w, left: len(b) / 3}
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
}

type cutter struct {
	http.ResponseWriter
	left int
}

func (c *cutter) Write(b []byte) (int, error) {
	if len(b) > c.left {
		c.ResponseWriter.Write(b[:c.left])
		panic(http.ErrAbortHandler)
	}
	c.left -= len(b)
	return c.ResponseWriter.Write(b)
}
