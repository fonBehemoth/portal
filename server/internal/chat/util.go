package chat

import (
	"database/sql"
	"strconv"
)

func strconvFormat(v int64) string { return strconv.FormatInt(v, 10) }

// DB is exposed only for wiring other modules' own tables into the same database file.
func (s *Service) DB() *sql.DB { return s.db }
