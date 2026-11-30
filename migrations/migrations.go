// Package migrations встраивает SQL-миграции в бинарник.
// Правила именования и применения — см. CLAUDE.md, раздел «Миграции».
package migrations

import "embed"

// FS содержит все файлы миграций вида NNNN_description.sql.
//
//go:embed *.sql
var FS embed.FS
