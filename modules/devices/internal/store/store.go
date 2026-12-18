// Package store owns the database schema "devices".
package store

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
