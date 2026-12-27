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
)

const downloadThreadFetch = 100

var errAwaitingLogin = errors.New("login required")

// 逐章下载。多线程模式下，当前章下载图片时，只提前查询下一章的地址。
func (w *downloadWorker) initComic() {
	if w.comic == nil || w.stopped() {
		return
	}
	downloadComicEventSend(w.comic)
	eps, err := comic_center2.ListDownloadEpByComicId(w.comic.ID)
	if err != nil {
		panic(err)
	}
	w.tryDAVBook(eps)
	var pending <-chan error
	defer func() {
		// 暂停或删除任务时，等本章的后台查询结束再释放任务。
		if pending != nil {
			<-pending
		}
	}()
	for i := range eps {
		if w.stopped() {
			return
		}
		w.ep = &eps[i]
		if w.ep.DownloadFinished || w.ep.DownloadFailed {
			continue
		}
		if pending != nil || !w.ep.FetchedPictures {
			var err error
			if pending != nil {
				err = <-pending
				pending = nil
			} else {
				err = w.fetchPictures(w.ep)
			}
			if err != nil {
				if errors.Is(err, errAwaitingLogin) {
					w.needsLogin = true
					continue
				}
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
		if i+1 < len(eps) && imageWorkerCount() > 1 {
			pending = w.prefetchEpisode(&eps[i+1])
		}
		if !w.loadPicture() {
			return
		}
		w.summaryEp()
	}
	if !w.needsLogin {
		w.summaryDownload()
	}
}

// 只有当前任务读写下一章。主循环读取查询结果后才会使用该章的图片信息。
func (w *downloadWorker) prefetchEpisode(ep *comic_center2.ComicDownloadEp) <-chan error {
	if ep.DownloadFinished || ep.DownloadFailed || ep.FetchedPictures {
		return nil
	}
	done := make(chan error, 1)
	go func() {
		defer func() {
			if v := recover(); v != nil {
				done <- fmt.Errorf("episode lookup: %v", v)
			}
		}()
		done <- w.fetchPictures(ep)
	}()
	return done
}

// 获取图片地址
func (w *downloadWorker) fetchPictures(downloadEp *comic_center2.ComicDownloadEp) error {
	var list []comic_center2.ComicDownloadPicture
	api := downloadClient()
	if api.Token == "" {
		return errAwaitingLogin
	}
	// 单页失败时只重试该页。所有页面成功后再一次性写入。
	for page := 1; ; page++ {
		if w.stopped() {
			return context.Canceled
		}
		rsp, err := api.ComicPicturePage(w.comic.ID, int(downloadEp.EpOrder), page)
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			if w.stopped() {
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
	if w.stopped() {
		return
	}
	downloadEventChannelMutex.Lock()
	defer downloadEventChannelMutex.Unlock()
	result, err := finalizeDownload(w.comic.ID)
	if err != nil {
		panic(err)
	}
	if result == nil {
		return
	}
	w.comic = result
	if result.DownloadFinished && result.ThumbLocalPath != "" {
		downloadAndExportLogo(result)
	}
	downloadComicEventSend(result)
	if result.DownloadFinished {
		scheduleDAVUpload(result.ID)
	}
}

// 分批读取图片。退出前等待当前批次的写入，避免跨章节更新进度。
func (w *downloadWorker) loadPicture() bool {
	for !w.stopped() {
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
	limit := min(imageWorkerCount(), len(pictures))
	// Each comic already has its own worker. Keep the normal single-image path
	// synchronous, checking for pause, deletion or a reduced limit on each page.
	if limit <= 1 {
		for i := range pictures {
			if w.stopped() {
				return false
			}
			w.downloadPicture(&pictures[i])
		}
		return true
	}
	slots := make(chan struct{}, limit)
	var wg sync.WaitGroup
	defer wg.Wait()
	for i := range pictures {
		slots <- struct{}{}
		if w.stopped() {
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
	if w.stopped() {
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
var downloadAndExportPath string

func exportDestination() string {
	downloadMu.Lock()
	defer downloadMu.Unlock()
	return downloadAndExportPath
}

// 边下载边导出(导出图片)
func downloadAndExport(
	downloadingComic *comic_center2.ComicDownload,
	downloadingEp *comic_center2.ComicDownloadEp,
	downloadingPicture *comic_center2.ComicDownloadPicture,
	buff []byte,
	format string,
) {
	destination := exportDestination()
	if destination == "" {
		return
	}
	if i, e := os.Stat(destination); e == nil {
		if i.IsDir() {
			// 进入漫画目录
			comicDir := path.Join(destination, utils2.ReasonableFileName(downloadingComic.Title))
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
	destination := exportDestination()
	if destination == "" {
		return
	}
	comicLogoPath := downloadPath(path.Join(downloadingComic.ID, "logo"))
	if _, e := os.Stat(comicLogoPath); e == nil {
		buff, e := ioutil.ReadFile(comicLogoPath)
		if e == nil {
			_, f, e := image.Decode(bytes.NewBuffer(buff))
			if e == nil {
				if i, e := os.Stat(destination); e == nil {
					if i.IsDir() {
						// 进入漫画目录
						comicDir := path.Join(destination, utils2.ReasonableFileName(downloadingComic.Title))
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
