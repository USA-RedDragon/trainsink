package store

import (
	"github.com/USA-RedDragon/trainsink/internal/config"
	"gorm.io/gorm"
)

func OpenDatabase(c config.Database) (*gorm.DB, error)           { return openDatabase(c) }
func MySQLDialect(c config.MySQLOptions) (gorm.Dialector, error) { return mysqlDialect(c) }
