package pikapika

import (
	"bytes"
	"context"
	"errors"
	_ "golang.org/x/image/webp"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io/ioutil"
	"net"
	"net/http"
	"pikapika/pikapika/database/comic_center"
	"sync"
	"time"
)

var mutexCounter = -1
var busMutex *sync.Mutex
var subMutexes []*sync.Mutex
var imageHttpClient *http.Client

const imageDownloadConcurrency = 8

// imageSwitchAddress
// 图片的分流直接使用 switchAddressPattern 可以正常使用
// 通过ping发现图片的分流地址与ip一致
// 这里为了域名与官方一致改为域名分流
var imageSwitchAddresses = map[int]string{
	1: "https://storage.wika" + "wika.xyz",
	2: "https://s2.pica" + "comic.com",
	3: "https://s3.pica" + "comic.com",
}

var imageSwitchAddress int

func init() {
	busMutex = &sync.Mutex{}
	for i := 0; i < imageDownloadConcurrency; i++ {
		subMutexes = append(subMutexes, &sync.Mutex{})
	}
	imageHttpClient = &http.Client{
		Transport: newImageTransport(func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		}),
	}
}

func newImageTransport(dial func(context.Context, string, string) (net.Conn, error)) *http.Transport {
	return &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          40,
		MaxIdleConnsPerHost:   10,
		MaxConnsPerHost:       10,
		TLSHandshakeTimeout:   time.Second * 10,
		ExpectContinueTimeout: time.Second,
		ResponseHeaderTimeout: time.Second * 10,
		IdleConnTimeout:       time.Second * 30,
		DialContext:           dial,
	}
}

// takeMutex limits parallel image downloads across all callers.
func takeMutex() *sync.Mutex {
	busMutex.Lock()
	defer busMutex.Unlock()
	mutexCounter = (mutexCounter + 1) % len(subMutexes)
	return subMutexes[mutexCounter]
}

func decodeInfoFromBuff(buff []byte) (image.Image, string, error) {
	buffer := bytes.NewBuffer(buff)
	return image.Decode(buffer)
}

func decodeFromFile(path string) ([]byte, image.Image, string, error) {
	b, e := ioutil.ReadFile(path)
	if e != nil {
		return nil, nil, "", e
	}
	i, f, e := decodeInfoFromBuff(b)
	if e != nil {
		return nil, nil, "", e
	}
	return b, i, f, e
}

func fetchOnce(httpClient *http.Client, fileServer string, path string) ([]byte, error) {
	m := takeMutex()
	m.Lock()
	defer m.Unlock()
	request, err := http.NewRequest("GET", fileServer+"/static/"+path, nil)
	if err != nil {
		return nil, err
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return nil, errors.New("code is not 200")
	}
	return ioutil.ReadAll(response.Body)
}

func fetchImageBytes(fileServer string, path string) ([]byte, error) {
	useClient := imageHttpClient
	if imageSwitchAddress == -1 {
		useClient = &client.Client
	}
	servers := []string{fileServer}
	if server, ok := imageSwitchAddresses[imageSwitchAddress]; ok && imageSwitchAddress != -1 {
		servers = []string{server, fileServer}
	}
	var lastErr error
	for _, server := range servers {
		buff, err := fetchOnce(useClient, server, path)
		if err == nil {
			return buff, nil
		}
		lastErr = err
	}
	// One retry after trying every configured source.
	time.Sleep(120 * time.Millisecond)
	if len(servers) > 0 {
		buff, err := fetchOnce(useClient, servers[len(servers)-1], path)
		if err == nil {
			return buff, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("image request failed")
	}
	return nil, lastErr
}

// 下载图片并decode
func decodeFromUrl(fileServer string, path string) ([]byte, image.Image, string, error) {
	buff, err := fetchImageBytes(fileServer, path)
	if err != nil {
		return nil, nil, "", err
	}
	img, format, err := decodeInfoFromBuff(buff)
	if err != nil {
		return nil, nil, "", err
	}
	return buff, img, format, err
}

// 只读取图片头信息，用于浏览缓存尺寸。
func decodeConfigFromUrl(fileServer string, path string) ([]byte, image.Config, string, error) {
	buff, err := fetchImageBytes(fileServer, path)
	if err != nil {
		return nil, image.Config{}, "", err
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(buff))
	if err != nil {
		return nil, image.Config{}, "", err
	}
	return buff, config, format, nil
}

// decodeFromCache 仅下载使用
func decodeFromCache(fileServer string, path string) ([]byte, image.Image, string, error) {
	cache := comic_center.FindRemoteImage(fileServer, path)
	if cache != nil {
		buff, err := ioutil.ReadFile(remotePath(cache.LocalPath))
		if err != nil {
			return nil, nil, "", err
		}
		img, format, err := decodeInfoFromBuff(buff)
		if err != nil {
			return nil, nil, "", err
		}
		return buff, img, format, err
	}
	return nil, nil, "", errors.New("not found")
}
