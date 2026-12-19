package pikapika

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io/ioutil"
	"os"
	"path"
	"path/filepath"
	comic_center2 "pikapika/pikapika/database/comic_center"
	utils2 "pikapika/pikapika/utils"
	"runtime/debug"
	"sync"
	"time"
)

// 使用协程进行后台下载
// downloadRunning 如果为false则停止下载
// downloadRestart 为true则取消从新启动下载功能

var downloadThreadCount = 1
var downloadComicCount = 1
var downloadThreadFetch = 100

var downloadRunning = false
var downloadRestart = false

var dlFlag = true

// 每个 worker 独立持有的下载状态 (漫画级并发)
type downloadWorker struct {
	comic *comic_center2.ComicDownload
	ep    *comic_center2.ComicDownloadEp
}

// 共享的待下载列表: 多个 worker 从这里认领不同的漫画
var downloadClaimMutex sync.Mutex
var pendingComics []comic_center2.ComicDownload
var pendingIndex = 0

// 程序启动后仅调用一次, 启动后台主管
func downloadBackground() {
	println("后台线程启动")
	if dlFlag {
		dlFlag = false
		go downloadSupervisor()
	}
}

// 主管: 按 downloadComicCount 维护多个并发下载漫画的 worker
func downloadSupervisor() {
	for {
		time.Sleep(time.Second * 3)
		count := downloadComicCount
		if count < 1 {
			count = 1
		}
		if count > 8 {
			count = 8
		}
		var wg sync.WaitGroup
		for i := 0; i < count; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				w := &downloadWorker{}
				defer func() {
					if recovered := recover(); recovered != nil {
						// 后台下载任务不能让整个桌面应用退出。
						fmt.Printf("download worker panic: %v\n%s\n", recovered, debug.Stack())
						if w.comic != nil {
							claimedComicsMutex.Lock()
							delete(claimedComics, w.comic.ID)
							claimedComicsMutex.Unlock()
						}
					}
				}()
				w.loop()
			}()
		}
		wg.Wait()
	}
}

// 已认领的漫画 (防止多个 worker 抢同一本)
var claimedComics = map[string]bool{}
var claimedComicsMutex sync.Mutex

// worker 主循环: 认领漫画 -> 处理 -> 回到循环
func (w *downloadWorker) loop() {
	for {
		w.loadComic()
	}
}

// 下载周期中, 每个下载单元会调用此方法, 如果返回true应该停止当前动作
func downloadHasStop() bool {
	if !downloadRunning {
		return true
	}
	if downloadRestart {
		downloadRestart = false
		return true
	}
	return false
}

// worker 从共享列表认领下一本未下载的漫画
func (w *downloadWorker) claimComic() *comic_center2.ComicDownload {
	downloadClaimMutex.Lock()
	defer downloadClaimMutex.Unlock()
	// 上一本漫画已处理完, 释放占用
	if w.comic != nil {
		claimedComicsMutex.Lock()
		delete(claimedComics, w.comic.ID)
		claimedComicsMutex.Unlock()
		w.comic = nil
	}
	for {
		// 从当前缓存列表找未被认领的漫画
		for pendingIndex < len(pendingComics) {
			c := pendingComics[pendingIndex]
			pendingIndex++
			claimedComicsMutex.Lock()
			claimed := claimedComics[c.ID]
			claimedComicsMutex.Unlock()
			if !claimed {
				claimedComicsMutex.Lock()
				claimedComics[c.ID] = true
				claimedComicsMutex.Unlock()
				return &c
			}
		}
		// 列表耗尽, 重新加载
		list, err := comic_center2.AllNeedDownload()
		if err != nil || len(list) == 0 {
			pendingComics = nil
			pendingIndex = 0
			return nil
		}
		// 过滤掉已被其他 worker 认领的漫画, 避免无限重载
		pendingComics = make([]comic_center2.ComicDownload, 0, len(list))
		pendingIndex = 0
		claimedComicsMutex.Lock()
		for _, c := range list {
			if !claimedComics[c.ID] {
				pendingComics = append(pendingComics, c)
			}
		}
		claimedComicsMutex.Unlock()
		if len(pendingComics) == 0 {
			pendingComics = nil
			return nil
		}
	}
}

// 删除下载任务, 当用户要删除下载的时候, 他会被加入删除队列, 而不是直接被删除, 以减少出错
func downloadDelete() bool {
	c, e := comic_center2.DeletingComic()
	if e != nil {
		panic(e)
	}
	if c != nil {
		os.RemoveAll(downloadPath(c.ID))
		e = comic_center2.TrueDelete(c.ID)
		if e != nil {
			panic(e)
		}
		return true
	}
	return false
}

// 加载并处理下一本需要下载的漫画 (worker 方法)
func (w *downloadWorker) loadComic() {
	// 每次下载完一个漫画, 或者启动的时候, 首先进行删除任务
	for downloadDelete() {
	}
	// 检测是否需要停止 (停止时稍等后重新进入)
	if downloadHasStop() {
		time.Sleep(time.Second * 3)
		return
	}
	// 认领下一本待下载漫画
	w.comic = w.claimComic()
	if w.comic == nil {
		// 没有任务, 尝试把已收藏但未下载的漫画加入下载队列
		syncFavoritesIfIdle()
		// 没有任务, 稍等后重试
		time.Sleep(time.Second * 3)
		return
	}
	w.initComic()
}

// 先下载当前章节，再查下一章的图片地址。已完成的章节不重复计数。
func (w *downloadWorker) initComic() {
	if w.comic == nil || downloadHasStop() {
		return
	}
	downloadComicEventSend(w.comic)
	eps, err := comic_center2.ListDownloadEpByComicId(w.comic.ID)
	if err != nil {
		panic(err)
	}
	for i := range eps {
		if downloadHasStop() {
			return
		}
		w.ep = &eps[i]
		if w.ep.DownloadFinished || w.ep.DownloadFailed {
			continue
		}
		if !w.ep.FetchedPictures {
			if err := w.fetchPictures(w.ep); err != nil {
				if errors.Is(err, context.Canceled) {
					return
				}
				if err := comic_center2.EpFailed(w.ep.ID); err != nil {
					panic(err)
				}
				continue
			}
			w.comic.SelectedPictureCount += w.ep.SelectedPictureCount
			downloadComicEventSend(w.comic)
		}
		if !w.loadPicture() {
			return
		}
		w.summaryEp()
	}
	w.summaryDownload()
}

// 获取图片地址
func (w *downloadWorker) fetchPictures(downloadEp *comic_center2.ComicDownloadEp) error {
	var list []comic_center2.ComicDownloadPicture
	api := downloadClient()
	if api.Token == "" {
		return errors.New("login required")
	}
	// 单页失败时只重试该页。所有页面成功后再一次性写入。
	for page := 1; ; page++ {
		if downloadHasStop() {
			return context.Canceled
		}
		rsp, err := api.ComicPicturePage(w.comic.ID, int(downloadEp.EpOrder), page)
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			if downloadHasStop() {
				return context.Canceled
			}
			rsp, err = api.ComicPicturePage(w.comic.ID, int(downloadEp.EpOrder), page)
		}
		if err != nil {
			return err
		}
		for _, doc := range rsp.Docs {
			list = append(list, comic_center2.ComicDownloadPicture{
				ID:           doc.Id,
				ComicId:      downloadEp.ComicId,
				EpId:         downloadEp.ID,
				EpOrder:      downloadEp.EpOrder,
				OriginalName: doc.Media.OriginalName,
				FileServer:   doc.Media.FileServer,
				Path:         doc.Media.Path,
			})
		}
		// 如果不是最后一页, 页码加1, 获取下一页
		if page >= rsp.Pages {
			break
		}
	}
	// 保存获取到的图片
	err := comic_center2.FetchPictures(downloadEp.ComicId, downloadEp.ID, &list)
	if err != nil {
		panic(err)
	}
	downloadEp.FetchedPictures = true
	downloadEp.SelectedPictureCount = int32(len(list))
	return err
}

// EP下载汇总
func (w *downloadWorker) summaryDownload() {
	// 暂停检测
	if downloadHasStop() {
		time.Sleep(time.Second * 3)
		return
	}
	// 加载这个漫画的所有EP
	list, err := comic_center2.ListDownloadEpByComicId(w.comic.ID)
	if err != nil {
		panic(err)
	}
	// 判断所有章节是否下载完成
	over := true
	for _, downloadEp := range list {
		over = over && downloadEp.DownloadFinished
	}
	if over {
		// 如果所有章节下载完成则下载成功
		downloadAndExportLogo(w.comic)
		err = comic_center2.DownloadSuccess(w.comic.ID)
		if err != nil {
			panic(err)
		}
		w.comic.DownloadFinished = true
		w.comic.DownloadFinishedTime = time.Now()
	} else {
		// 否则下载失败
		err = comic_center2.DownloadFailed(w.comic.ID)
		if err != nil {
			panic(err)
		}
		w.comic.DownloadFailed = true
	}
	// 向前端发送下载状态
	downloadComicEventSend(w.comic)
	// 去下载下一个漫画
}

// 分批读取图片。退出前等待当前批次的写入，避免跨章节更新进度。
func (w *downloadWorker) loadPicture() bool {
	for !downloadHasStop() {
		pictures, err := comic_center2.LoadNeedDownloadPictures(w.ep.ID, downloadThreadFetch)
		if err != nil {
			panic(err)
		}
		if len(*pictures) == 0 {
			return true
		}
		if !w.downloadBatch(*pictures) {
			return false
		}
	}
	return false
}

func (w *downloadWorker) downloadBatch(pictures []comic_center2.ComicDownloadPicture) bool {
	slots := make(chan struct{}, max(1, min(downloadThreadCount, len(pictures))))
	var wg sync.WaitGroup
	defer wg.Wait()
	for i := range pictures {
		slots <- struct{}{}
		if downloadHasStop() {
			return false
		}
		wg.Add(1)
		go func(picture *comic_center2.ComicDownloadPicture) {
			defer wg.Done()
			defer func() { <-slots }()
			defer func() {
				if recovered := recover(); recovered != nil {
					fmt.Printf("download picture panic: %v\n%s\n", recovered, debug.Stack())
				}
			}()
			w.downloadPicture(picture)
		}(&pictures[i])
	}
	return true
}

var downloadEventChannelMutex = sync.Mutex{}

// 这里不能使用暂停检测, 多次检测会导致问题
func (w *downloadWorker) downloadPicture(downloadingPicture *comic_center2.ComicDownloadPicture) {
	// 网络层负责切换线路和重试，磁盘错误不重复下载。
	if err := w.downloadThePicture(downloadingPicture); err != nil {
		if err := comic_center2.PictureFailed(downloadingPicture.ID); err != nil {
			panic(err)
		}
		return
	}
	downloadEventChannelMutex.Lock()
	defer downloadEventChannelMutex.Unlock()
	downloadingPicture.DownloadFinished = true
	w.ep.DownloadPictureCount++
	w.comic.DownloadPictureCount++
	downloadComicEventSend(w.comic)
}

// 下载指定图片
func (w *downloadWorker) downloadThePicture(picturePoint *comic_center2.ComicDownloadPicture) error {
	// 图片保存位置使用相对路径储存, 使用绝对路径操作
	picturePath := fmt.Sprintf("%s/%d/%d", picturePoint.ComicId, picturePoint.EpOrder, picturePoint.RankInEp)
	realPath := downloadPath(picturePath)
	// 从缓存获取图片
	buff, img, format, err := decodeFromCache(picturePoint.FileServer, picturePoint.Path)
	if err != nil {
		// 若缓存不存在, 则从网络获取
		buff, img, format, err = decodeFromUrl(picturePoint.FileServer, picturePoint.Path)
	}
	if err != nil {
		return err
	}
	// 将图片保存到文件
	dir := filepath.Dir(realPath)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		os.Mkdir(dir, utils2.CreateDirMode)
	}
	err = ioutil.WriteFile(downloadPath(picturePath), buff, utils2.CreateFileMode)
	if err != nil {
		return err
	}
	// 下载时同时导出
	downloadAndExport(w.comic, w.ep, picturePoint, buff, format)
	// 存入数据库
	return comic_center2.PictureSuccess(
		picturePoint.ComicId,
		picturePoint.EpId,
		picturePoint.ID,
		int64(len(buff)),
		format,
		int32(img.Bounds().Dx()),
		int32(img.Bounds().Dy()),
		picturePath,
	)
}

// EP 下载内容汇总
func (w *downloadWorker) summaryEp() {
	// 暂停检测
	if downloadHasStop() {
		time.Sleep(time.Second * 3)
		return
	}
	// 找到所有下载的图片
	list, err := comic_center2.ListDownloadPictureByEpId(w.ep.ID)
	if err != nil {
		panic(err)
	}
	// 全部下载完成置为成功, 否则置为失败
	over := true
	for _, downloadPicture := range list {
		over = over && downloadPicture.DownloadFinished
	}
	if over {
		err = comic_center2.EpSuccess(w.ep.ComicId, w.ep.ID)
		w.comic.DownloadEpCount++
		if err != nil {
			panic(err)
		}
	} else {
		err = comic_center2.EpFailed(w.ep.ID)
		if err != nil {
			panic(err)
		}
	}
}

// 边下载边导出(导出路径)
var downloadAndExportPath = ""

// 边下载边导出(导出图片)
func downloadAndExport(
	downloadingComic *comic_center2.ComicDownload,
	downloadingEp *comic_center2.ComicDownloadEp,
	downloadingPicture *comic_center2.ComicDownloadPicture,
	buff []byte,
	format string,
) {
	if downloadAndExportPath == "" {
		return
	}
	if i, e := os.Stat(downloadAndExportPath); e == nil {
		if i.IsDir() {
			// 进入漫画目录
			comicDir := path.Join(downloadAndExportPath, utils2.ReasonableFileName(downloadingComic.Title))
			i, e = os.Stat(comicDir)
			if e != nil {
				if os.IsNotExist(e) {
					e = os.Mkdir(comicDir, utils2.CreateDirMode)
				} else {
					return
				}
			}
			if e != nil {
				return
			}
			// 进入章节目录
			epDir := path.Join(comicDir, utils2.ReasonableFileName(fmt.Sprintf("%02d - ", downloadingEp.EpOrder)+downloadingEp.Title))
			i, e = os.Stat(epDir)
			if e != nil {
				if os.IsNotExist(e) {
					e = os.Mkdir(epDir, utils2.CreateDirMode)
				} else {
					return
				}
			}
			if e != nil {
				return
			}
			// 写入文件
			filePath := path.Join(epDir, fmt.Sprintf("%03d.%s", downloadingPicture.RankInEp, aliasFormat(format)))
			ioutil.WriteFile(filePath, buff, utils2.CreateFileMode)
		}
	}
}

// 边下载边导出(导出logo)
func downloadAndExportLogo(
	downloadingComic *comic_center2.ComicDownload,
) {
	if downloadAndExportPath == "" {
		return
	}
	comicLogoPath := downloadPath(path.Join(downloadingComic.ID, "logo"))
	if _, e := os.Stat(comicLogoPath); e == nil {
		buff, e := ioutil.ReadFile(comicLogoPath)
		if e == nil {
			_, f, e := image.Decode(bytes.NewBuffer(buff))
			if e == nil {
				if i, e := os.Stat(downloadAndExportPath); e == nil {
					if i.IsDir() {
						// 进入漫画目录
						comicDir := path.Join(downloadAndExportPath, utils2.ReasonableFileName(downloadingComic.Title))
						i, e = os.Stat(comicDir)
						if e != nil {
							if os.IsNotExist(e) {
								e = os.Mkdir(comicDir, utils2.CreateDirMode)
							}
						}
						if e != nil {
							return
						}
						// 写入文件
						filePath := path.Join(comicDir, fmt.Sprintf("%s.%s", "logo", aliasFormat(f)))
						ioutil.WriteFile(filePath, buff, utils2.CreateFileMode)
					}
				}
			}
		}
	}
}

// jpeg的拓展名
func aliasFormat(format string) string {
	if format == "jpeg" {
		return "jpg"
	}
	return format
}
