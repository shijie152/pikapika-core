package utils

import (
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"log"
	"os"
	"time"
)

var (
	CreateDirMode  = os.FileMode(0700)
	CreateFileMode = os.FileMode(0600)
	GormConfig     = newGormConfig()
)

func newGormConfig() *gorm.Config {
	level := logger.Warn
	if os.Getenv("PIPA_DEBUG_SQL") == "1" {
		level = logger.Info
	}
	return &gorm.Config{Logger: logger.New(
		log.New(os.Stdout, "\r\n", log.LstdFlags),
		logger.Config{
			SlowThreshold:             time.Second,
			LogLevel:                  level,
			IgnoreRecordNotFoundError: true,
			Colorful:                  false,
		},
	)}
}

func UUID() string {
	return uuid.New().String()
}
