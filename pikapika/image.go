package pikapika

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/ioutil"
	"net"
	"net/http"
	"pikapika/pikapika/database/comic_center"
	"time"

	_ "golang.org/x/image/webp"
	"golang.org/x/sync/singleflight"
)

const (
	imageDownloadConcurrency = 8
	imageIdleTimeout         = 6 * time.Second
	imageTotalTimeout        = time.Minute
)

var imageSlots = make(chan struct{}, imageDownloadConcurrency)
var imageTransfers singleflight.Group
var remoteImageLoads singleflight.Group
var imageHttpClient *http.Client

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

type imageStatusError int

func (e imageStatusError) Error() string {
	return fmt.Sprintf("image request failed with HTTP %d", int(e))
}

// A slow transfer can continue while it receives data. A stalled transfer
// must release its slot even if the server already sent the headers.
type imageReader struct {
	io.Reader
	timer *time.Timer
	idle  time.Duration
}

func (r imageReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.timer.Reset(r.idle)
	}
	return n, err
}

func fetchOnce(ctx context.Context, httpClient *http.Client, fileServer, path string, idle time.Duration) ([]byte, error) {
	select {
	case imageSlots <- struct{}{}:
		defer func() { <-imageSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	attempt, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	request, err := http.NewRequestWithContext(attempt, http.MethodGet, fileServer+"/static/"+path, nil)
	if err != nil {
		return nil, err
	}
	timer := time.AfterFunc(idle, func() { cancel(context.DeadlineExceeded) })
	defer timer.Stop()
	response, err := httpClient.Do(request)
	if err != nil {
		if cause := context.Cause(attempt); cause != nil {
			return nil, cause
		}
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, imageStatusError(response.StatusCode)
	}
	timer.Reset(idle)
	data, err := io.ReadAll(imageReader{response.Body, timer, idle})
	if cause := context.Cause(attempt); cause != nil {
		return nil, cause
	}
	return data, err
}

func canRetryImage(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var status imageStatusError
	if errors.As(err, &status) {
		return status == http.StatusRequestTimeout || status >= 500
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return !netErr.Timeout()
	}
	return errors.Is(err, io.ErrUnexpectedEOF)
}

func fetchImageBytes(fileServer, path string) ([]byte, error) {
	clientMu.RLock()
	address := imageSwitchAddress
	httpClient := *imageHttpClient
	if address == -1 {
		httpClient = client.Client
	}
	mirror := imageSwitchAddresses[address]
	clientMu.RUnlock()

	key := fmt.Sprintf("%d\x00%s\x00%s", address, fileServer, path)
	data, err, _ := imageTransfers.Do(key, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.Background(), imageTotalTimeout)
		defer cancel()
		if mirror != "" && mirror != fileServer {
			if buf, err := fetchOnce(ctx, &httpClient, mirror, path, imageIdleTimeout); err == nil {
				return buf, nil
			}
		}
		buf, err := fetchOnce(ctx, &httpClient, fileServer, path, imageIdleTimeout)
		if err == nil || !canRetryImage(err) {
			return buf, err
		}
		// Only the original source gets a second attempt. All callers share it.
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(120 * time.Millisecond):
			return fetchOnce(ctx, &httpClient, fileServer, path, imageIdleTimeout)
		}
	})
	if err != nil {
		return nil, err
	}
	return data.([]byte), nil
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
