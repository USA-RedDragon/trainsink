package store

import (
	"database/sql"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"gorm.io/gorm"
)

func MaxConnections(st Store) int {
	if d, ok := st.(*database); ok {
		return d.pool.Stats().MaxOpenConnections
	}
	return -1
}

func PoolForTest(s Store) *sql.DB {
	d, ok := s.(*database)
	if !ok {
		panic("expected database")
	}
	return d.pool
}

func OpenDatabase(c config.Database) (*gorm.DB, error)           { return openDatabase(c) }
func MySQLDialect(c config.MySQLOptions) (gorm.Dialector, error) { return mysqlDialect(c) }
