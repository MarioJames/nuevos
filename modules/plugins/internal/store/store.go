// Package store owns the database schema "plugins".
package store

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
