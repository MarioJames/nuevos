// Package store owns the database schema "notices".
package store

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
