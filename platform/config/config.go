// Package config holds what every section of the configuration needs. Secrets
// stay in environment variables that the file names, so the file is safe to commit.
package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
)

// Read decodes one JSON file or section strictly: a typo must not silently turn something off.
func Read(section json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(section))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// HTTPURL checks an address.
func HTTPURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("%q is not an http(s) URL", s)
	}
	return nil
}

// Secret reads the environment variable that a setting names.
func Secret(env string) (string, error) {
	if v := os.Getenv(env); env != "" && v != "" {
		return v, nil
	}
	return "", fmt.Errorf("environment variable %q is empty", env)
}

// Env returns an environment variable or its default.
func Env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
