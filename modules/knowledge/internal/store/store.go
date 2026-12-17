// Package store owns the database schema "knowledge".
package store

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
