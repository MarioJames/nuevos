// Package store owns the database schema "chat".
package store

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
