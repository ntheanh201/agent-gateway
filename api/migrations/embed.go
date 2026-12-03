// Package migrations embeds the SQL migrations shared with the Node.js API.
package migrations

import "embed"

// FS contains every *.sql migration in numeric filename order.
//
//go:embed *.sql
var FS embed.FS
