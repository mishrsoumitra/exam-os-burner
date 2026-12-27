// Package cloud signs a person in with Google and fetches files from S3.
//
// There are no AWS keys in the app. AWS itself checks the Google sign-in and
// hands out read access that lasts one hour, and only to listed people.
package cloud

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"

	"examburner/internal/config"
)

type Client struct {
	Cfg  *config.Config
	HTTP *http.Client
}

func New(c *config.Config) *Client {
	return &Client{c, &http.Client{Timeout: 30 * time.Second}}
}

type Person struct{ Sub, Email string }

// Login is one sign-in attempt.
type Login struct {
	URL                              string
	State                            string
	nonce, verifier, redirect, token string
}

func random() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (c *Client) get(ctx context.Context, u string, v any) error {
	r, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return err
	}
	return c.do(r, v)
}

func (c *Client) do(r *http.Request, v any) error {
	resp, err := c.HTTP.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		var e struct {
			Error string `json:"error"`
		}
		json.Unmarshal(b, &e)
		return fmt.Errorf("%s answered %d %s", r.URL.Host, resp.StatusCode, e.Error)
	}
	return json.Unmarshal(b, v)
}

// Begin prepares the address to open in the browser.
func (c *Client) Begin(ctx context.Context, redirect string) (*Login, error) {
	var d struct {
		Auth  string `json:"authorization_endpoint"`
		Token string `json:"token_endpoint"`
	}
	if err := c.get(ctx, c.Cfg.Issuer+"/.well-known/openid-configuration", &d); err != nil {
		return nil, fmt.Errorf("could not reach the sign-in service: %w", err)
	}
	l := &Login{State: random(), nonce: random(), verifier: random(), redirect: redirect, token: d.Token}
	h := sha256.Sum256([]byte(l.verifier))
	l.URL = d.Auth + "?" + url.Values{
		"response_type":         {"code"},
		"client_id":             {c.Cfg.ClientID},
		"redirect_uri":          {redirect},
		"scope":                 {"openid email"},
		"state":                 {l.State},
		"nonce":                 {l.nonce},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(h[:])},
		"code_challenge_method": {"S256"},
		"hd":                    {c.Cfg.Domain},
		"prompt":                {"select_account"},
	}.Encode()
	return l, nil
}

// DeniedError means that Google accepted the person but AWS did not.
type DeniedError struct{ Person Person }

func (e *DeniedError) Error() string {
	return fmt.Sprintf("%s is not on the list of people who may write exam drives. Ask your administrator to add account number %s", e.Person.Email, e.Person.Sub)
}

// Session can read the storage until its AWS access runs out.
type Session struct {
	Person  Person
	Expires time.Time
	bucket  string
	s3      *s3.Client
}

func (c *Client) Finish(ctx context.Context, l *Login, code string) (*Session, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {l.redirect},
		"client_id":     {c.Cfg.ClientID},
		"client_secret": {c.Cfg.ClientSecret},
		"code_verifier": {l.verifier},
	}
	r, err := http.NewRequestWithContext(ctx, "POST", l.token, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var t struct {
		IDToken string `json:"id_token"`
	}
	if err := c.do(r, &t); err != nil {
		return nil, fmt.Errorf("sign-in failed: %w", err)
	}
	p, err := c.claims(t.IDToken, l.nonce)
	if err != nil {
		return nil, fmt.Errorf("sign-in failed: %w", err)
	}

	st := sts.New(sts.Options{Region: c.Cfg.Region, Credentials: aws.AnonymousCredentials{}, BaseEndpoint: c.endpoint()})
	out, err := st.AssumeRoleWithWebIdentity(ctx, &sts.AssumeRoleWithWebIdentityInput{
		RoleArn:          &c.Cfg.RoleARN,
		RoleSessionName:  aws.String("google-" + p.Sub),
		WebIdentityToken: &t.IDToken,
		DurationSeconds:  aws.Int32(3600),
	})
	var ae smithy.APIError
	if errors.As(err, &ae) && ae.ErrorCode() == "AccessDenied" {
		return nil, &DeniedError{p}
	}
	if err != nil {
		return nil, fmt.Errorf("AWS did not accept the sign-in: %w", err)
	}
	k := out.Credentials
	return &Session{
		Person:  p,
		Expires: *k.Expiration,
		bucket:  c.Cfg.Bucket,
		s3: s3.New(s3.Options{
			Region:       c.Cfg.Region,
			Credentials:  credentials.NewStaticCredentialsProvider(*k.AccessKeyId, *k.SecretAccessKey, *k.SessionToken),
			BaseEndpoint: c.endpoint(),
			UsePathStyle: c.Cfg.AWSEndpoint != "",
		}),
	}, nil
}

func (c *Client) endpoint() *string {
	if c.Cfg.AWSEndpoint == "" {
		return nil
	}
	return &c.Cfg.AWSEndpoint
}

// claims reads the ID token. Its signature is not checked here because it came
// straight from Google over TLS, and AWS checks it before giving any access.
func (c *Client) claims(tok, nonce string) (p Person, err error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return p, errors.New("no ID token")
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return p, errors.New("bad ID token")
	}
	var v struct {
		Iss, Aud, Sub, Nonce, Email, HD string
		Verified                        bool `json:"email_verified"`
		Exp                             int64
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return p, errors.New("bad ID token")
	}
	switch {
	case v.Iss != c.Cfg.Issuer && "https://"+v.Iss != c.Cfg.Issuer:
		return p, errors.New("the ID token came from another service")
	case v.Aud != c.Cfg.ClientID:
		return p, errors.New("the ID token is for another app")
	case v.Nonce != nonce:
		return p, errors.New("the ID token belongs to another sign-in")
	case time.Now().After(time.Unix(v.Exp, 0)):
		return p, errors.New("the ID token expired; check this computer's clock")
	case v.Sub == "" || !v.Verified:
		return p, errors.New("the account's email address is not verified")
	case v.HD != c.Cfg.Domain:
		return p, fmt.Errorf("use your %s account, not %s", c.Cfg.Domain, v.Email)
	}
	return Person{v.Sub, v.Email}, nil
}

// Small reads an object that must not be larger than max.
func (s *Session) Small(ctx context.Context, key string, max int64) ([]byte, error) {
	o, err := s.s3.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &key})
	if err != nil {
		return nil, err
	}
	defer o.Body.Close()
	b, err := io.ReadAll(io.LimitReader(o.Body, max+1))
	if err == nil && int64(len(b)) > max {
		err = fmt.Errorf("%s is too large", key)
	}
	return b, err
}

// Download writes exactly size bytes. After a dropped connection it goes on
// from where it stopped, and it gives up after five tries with no new data.
func (s *Session) Download(ctx context.Context, key string, size int64, w io.WriterAt, progress func(int64)) error {
	var off int64
	for try := 0; off < size; {
		n, err := s.part(ctx, key, off, size, w, progress)
		off += n
		if n > 0 {
			try = 0
		}
		if off >= size {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var ae smithy.APIError
		if errors.As(err, &ae) && ae.ErrorFault() == smithy.FaultClient {
			return err
		}
		if try++; try == 5 {
			return fmt.Errorf("the download kept failing: %w", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(try) * time.Second):
		}
	}
	return nil
}

func (s *Session) part(ctx context.Context, key string, off, size int64, w io.WriterAt, progress func(int64)) (int64, error) {
	o, err := s.s3.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &key, Range: aws.String(fmt.Sprintf("bytes=%d-%d", off, size-1))})
	if err != nil {
		return 0, err
	}
	defer o.Body.Close()
	if want := fmt.Sprintf("bytes %d-", off); !strings.HasPrefix(aws.ToString(o.ContentRange), want) {
		return 0, errors.New("the storage sent the wrong part of the file")
	}
	buf, done := make([]byte, 1<<20), int64(0)
	r := io.LimitReader(o.Body, size-off)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if _, werr := w.WriteAt(buf[:n], off+done); werr != nil {
				return done, werr
			}
			done += int64(n)
			progress(off + done)
		}
		if err == io.EOF {
			return done, io.ErrUnexpectedEOF
		}
		if err != nil {
			return done, err
		}
	}
}
