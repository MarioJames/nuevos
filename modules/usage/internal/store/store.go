// Package store owns the database schema "usage".
package store

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
