// Package config holds the settings that are compiled into the app. They are
// not read from the computer it runs on, so nobody can point an existing copy
// at another storage or another signing key.
package config

import (
	"embed"
	"encoding/json"
	"errors"
)

type Config struct {
	ClientID string `json:"google_client_id"`
	// Google issues a "secret" for desktop apps but does not treat it as one,
	// because it ships inside every copy. PKCE protects the sign-in.
	ClientSecret string   `json:"google_client_secret"`
	Domain       string   `json:"google_workspace_domain"`
	Region       string   `json:"aws_region"`
	RoleARN      string   `json:"aws_role_arn"`
	Bucket       string   `json:"aws_bucket"`
	Keys         []string `json:"trusted_keys"`

	// Only the demo and the tests change these.
	Issuer      string `json:"-"`
	AWSEndpoint string `json:"-"`
	Demo        bool   `json:"-"`
}

//go:embed config*.json
var files embed.FS

func Load() (*Config, error) {
	b, err := files.ReadFile("config.json")
	if err != nil {
		return nil, errors.New("this copy was built without internal/config/config.json, see docs/SETUP.md")
	}
	c := &Config{Issuer: "https://accounts.google.com"}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, err
	}
	if c.ClientID == "" || c.Domain == "" || c.Region == "" || c.RoleARN == "" || c.Bucket == "" || len(c.Keys) == 0 {
		return nil, errors.New("internal/config/config.json is incomplete, see docs/SETUP.md")
	}
	return c, nil
}
