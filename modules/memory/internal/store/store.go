// Package store owns the database schema "memory".
package store

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
