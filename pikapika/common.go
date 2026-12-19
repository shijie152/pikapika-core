package pikapika

import (
	"encoding/json"
	"pikapika/pikapika/database/comic_center"
	"pikapika/pikapika/database/network_cache"
	"sync"
	"time"
)

// EventNotify EventChannel 总线
var EventNotify func(message string)
var eventMu sync.RWMutex

// SetEventNotify lets the host register a listener after downloads start.
func SetEventNotify(notify func(string)) {
	eventMu.Lock()
	EventNotify = notify
	eventMu.Unlock()
}

// 所有的EventChannel都是从这里发出, 格式为json, function代表了是什么事件, content是消息的内容
// 消息传到前端后由前端调度分发
func onEvent(function string, content string) {
	eventMu.RLock()
	event := EventNotify
	eventMu.RUnlock()
	if event != nil {
		message := map[string]string{
			"function": function,
			"content":  content,
		}
		buff, err := json.Marshal(message)
		if err == nil {
			event(string(buff))
		} else {
			print("SEND ERR?")
		}
	}
}

// 发送下载的事件
func downloadComicEventSend(comicDownload *comic_center.ComicDownload) {
	buff, err := json.Marshal(comicDownload)
	if err == nil {
		onEvent("DOWNLOAD", string(buff))
	} else {
		print("SEND ERR?")
	}
}

// 发送导出的事件
func notifyExport(str string) {
	onEvent("EXPORT", str)
}

type cacheFlight struct {
	done  chan struct{}
	value string
	err   error
}

var cacheFlights = struct {
	sync.Mutex
	items map[string]*cacheFlight
}{items: map[string]*cacheFlight{}}

// 缓存接口：新鲜缓存直接返回；过期缓存先返回并后台刷新；同 key 请求合并。
func cacheable(key string, expire time.Duration, reload func() (interface{}, error)) (string, error) {
	if cache := network_cache.LoadCache(key, expire); cache != "" {
		return cache, nil
	}
	if stale, ok := network_cache.LoadAnyCache(key); ok {
		go refreshCache(key, reload)
		return stale, nil
	}
	return loadCacheOnce(key, reload)
}

func refreshCache(key string, reload func() (interface{}, error)) {
	if _, err := loadCacheOnce(key, reload); err == nil {
		onEvent("CACHE_REFRESH", key)
	}
}

func loadCacheOnce(key string, reload func() (interface{}, error)) (string, error) {
	cacheFlights.Lock()
	if flight, ok := cacheFlights.items[key]; ok {
		cacheFlights.Unlock()
		<-flight.done
		return flight.value, flight.err
	}
	flight := &cacheFlight{done: make(chan struct{})}
	cacheFlights.items[key] = flight
	cacheFlights.Unlock()

	value, err := reloadAndSave(key, reload)
	flight.value = value
	flight.err = err
	close(flight.done)

	cacheFlights.Lock()
	delete(cacheFlights.items, key)
	cacheFlights.Unlock()
	return value, err
}

func reloadAndSave(key string, reload func() (interface{}, error)) (string, error) {
	obj, err := reload()
	if err != nil {
		return "", err
	}
	buff, err := json.Marshal(obj)
	if err != nil {
		return "", err
	}
	cache := string(buff)
	network_cache.SaveCache(key, cache)
	return cache, nil
}

// 将interface序列化成字符串, 方便与flutter通信
func serialize(point interface{}, err error) (string, error) {
	if err != nil {
		return "", err
	}
	buff, err := json.Marshal(point)
	return string(buff), nil
}
