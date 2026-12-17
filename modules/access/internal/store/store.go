// Package store owns the database schema "access".
package store

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
