package utils

import (
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// OpenSQLite opens a cache database with settings suited to concurrent reads.
func OpenSQLite(databasePath string) (*gorm.DB, error) {
	dsn := databasePath +
		"?_busy_timeout=5000&_journal_mode=WAL&_synchronous=NORMAL"
	db, err := gorm.Open(sqlite.Open(dsn), GormConfig)
	if err != nil {
		return nil, err
	}
	sqlDB, err := db.DB()
	if err == nil {
		sqlDB.SetMaxOpenConns(4)
		sqlDB.SetMaxIdleConns(4)
	}
	return db, nil
}
