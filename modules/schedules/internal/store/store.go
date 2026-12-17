// Package store owns the database schema "schedules".
package store

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
