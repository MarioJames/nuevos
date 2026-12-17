// Package store owns the database schema "agents".
package store

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
