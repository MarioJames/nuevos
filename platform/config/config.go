// Package config holds what every section of the configuration needs. The
// sections are stored in the database; a secret is stored apart, encrypted, and
// a section names it.
package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	"github.com/MarioJames/nuevos/module"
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

// Secret reads a secret of the section that the setting names. It was saved
// with "nuevos secret set <section> <name>".
func Secret(ctx context.Context, secrets module.Secrets, name string) (string, error) {
	if name == "" {
		return "", errors.New("the name of a secret is missing")
	}
	v, err := secrets.Get(ctx, "", name)
	if errors.Is(err, module.ErrNoSecret) {
		return "", fmt.Errorf("the secret %q is not set", name)
	}
	if err != nil {
		return "", err
	}
	return v.Reveal(), nil
}
