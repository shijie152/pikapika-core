package network_cache

import (
	"errors"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"path"
	"pikapika/pikapika/utils"
	"sync"
	"time"
)

var mutex = sync.RWMutex{}
var db *gorm.DB

type memoryCacheEntry struct {
	value     string
	updatedAt time.Time
}

var memoryCache = struct {
	sync.RWMutex
	items map[string]memoryCacheEntry
}{items: map[string]memoryCacheEntry{}}

const memoryCacheLimit = 2048

func memorySet(key, value string, updatedAt time.Time) {
	memoryCache.Lock()
	defer memoryCache.Unlock()
	if len(memoryCache.items) >= memoryCacheLimit {
		for evictedKey := range memoryCache.items {
			delete(memoryCache.items, evictedKey)
			if len(memoryCache.items) < memoryCacheLimit {
				break
			}
		}
	}
	memoryCache.items[key] = memoryCacheEntry{value: value, updatedAt: updatedAt}
}

func memoryGet(key string) (memoryCacheEntry, bool) {
	memoryCache.RLock()
	defer memoryCache.RUnlock()
	entry, ok := memoryCache.items[key]
	return entry, ok
}

func memoryDelete(key string) {
	memoryCache.Lock()
	defer memoryCache.Unlock()
	delete(memoryCache.items, key)
}

func memoryClear() {
	memoryCache.Lock()
	defer memoryCache.Unlock()
	memoryCache.items = map[string]memoryCacheEntry{}
}

type NetworkCache struct {
	gorm.Model
	K string `gorm:"index:uk_k,unique"`
	V string
}

func InitDBConnect(databaseDir string) {
	mutex.Lock()
	defer mutex.Unlock()
	var err error
	db, err = utils.OpenSQLite(path.Join(databaseDir, "network_cache.db"))
	if err != nil {
		panic("failed to connect database")
	}
	memoryClear()
	db.AutoMigrate(&NetworkCache{})
}

func LoadCache(key string, expire time.Duration) string {
	now := time.Now()
	if entry, ok := memoryGet(key); ok && entry.updatedAt.After(now.Add(expire*-1)) {
		return entry.value
	}
	mutex.RLock()
	defer mutex.RUnlock()
	var cache NetworkCache
	err := db.First(&cache, "k = ? AND updated_at > ?", key, now.Add(expire*-1)).Error
	if err == nil {
		memorySet(key, cache.V, cache.UpdatedAt)
		return cache.V
	}
	if gorm.ErrRecordNotFound == err {
		return ""
	}
	panic(errors.New("?"))
}

// LoadAnyCache returns the latest value even when it is expired.
func LoadAnyCache(key string) (string, bool) {
	if entry, ok := memoryGet(key); ok {
		return entry.value, true
	}
	mutex.RLock()
	defer mutex.RUnlock()
	var cache NetworkCache
	err := db.First(&cache, "k = ?", key).Error
	if err == nil {
		memorySet(key, cache.V, cache.UpdatedAt)
		return cache.V, true
	}
	if gorm.ErrRecordNotFound == err {
		return "", false
	}
	panic(errors.New("?"))
}

func SaveCache(key string, value string) {
	mutex.Lock()
	defer mutex.Unlock()
	db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "k"}},
		DoUpdates: clause.AssignmentColumns([]string{"created_at", "updated_at", "v"}),
	}).Create(&NetworkCache{
		K: key,
		V: value,
	})
	memorySet(key, value, time.Now())
}

func RemoveCache(key string) error {
	mutex.Lock()
	defer mutex.Unlock()
	err := db.Unscoped().Delete(&NetworkCache{}, "k = ?", key).Error
	if err == gorm.ErrRecordNotFound {
		memoryDelete(key)
		return nil
	}
	if err == nil {
		memoryDelete(key)
	}
	return err
}

func RemoveCaches(like string) error {
	mutex.Lock()
	defer mutex.Unlock()
	err := db.Unscoped().Delete(&NetworkCache{}, "k LIKE ?", like).Error
	if err == gorm.ErrRecordNotFound {
		memoryClear()
		return nil
	}
	if err == nil {
		memoryClear()
	}
	return err
}

func RemoveAll() error {
	mutex.Lock()
	defer mutex.Unlock()
	err := db.Unscoped().Delete(&NetworkCache{}, "1 = 1").Error
	if err != nil {
		return err
	}
	memoryClear()
	return db.Raw("VACUUM").Error
}

func RemoveEarliest(earliest time.Time) error {
	mutex.Lock()
	defer mutex.Unlock()
	result := db.Unscoped().Where("strftime('%s',updated_at) < strftime('%s',?)", earliest).
		Delete(&NetworkCache{})
	if result.Error != nil {
		return result.Error
	}
	memoryCache.Lock()
	for key, entry := range memoryCache.items {
		if entry.updatedAt.Before(earliest) {
			delete(memoryCache.items, key)
		}
	}
	memoryCache.Unlock()
	if result.RowsAffected == 0 {
		return nil
	}
	return db.Raw("VACUUM").Error
}
