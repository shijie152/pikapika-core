package pikapika

import (
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	source "github.com/niuhuan/pica-go"
	"image/jpeg"
	"io/ioutil"
	"net/http"
	"os"
	path2 "path"
	"pikapika/pikapika/database/comic_center"
	"pikapika/pikapika/database/network_cache"
	"pikapika/pikapika/database/properties"
	"pikapika/pikapika/utils"
	"strconv"
	"sync"
	"time"
)

var debugFlatInvoke = os.Getenv("PIPA_DEBUG_FLAT") == "1"

func truncateStr(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

var (
	remoteDir   string
	downloadDir string
	tmpDir      string
	homeDir     string
)

var initMu sync.Mutex
var initFlag bool

const remoteImageTouchInterval = time.Hour

var remoteImageTouches = struct {
	sync.Mutex
	last map[uint]time.Time
}{last: map[uint]time.Time{}}

func shouldTouchRemoteImage(image *comic_center.RemoteImage) bool {
	now := time.Now()
	if now.Sub(image.UpdatedAt) < remoteImageTouchInterval {
		return false
	}
	remoteImageTouches.Lock()
	defer remoteImageTouches.Unlock()
	if last, ok := remoteImageTouches.last[image.ID]; ok &&
		now.Sub(last) < remoteImageTouchInterval {
		return false
	}
	if len(remoteImageTouches.last) > 4096 {
		for id, last := range remoteImageTouches.last {
			if now.Sub(last) >= remoteImageTouchInterval {
				delete(remoteImageTouches.last, id)
			}
		}
	}
	remoteImageTouches.last[image.ID] = now
	return true
}

func InitPlugin(_remoteDir string, _downloadDir string, _tmpDir string) {
	initMu.Lock()
	defer initMu.Unlock()
	if initFlag {
		return
	}
	initFlag = true
	remoteDir = _remoteDir
	homeDir = path2.Dir(path2.Dir(remoteDir))
	downloadDir = _downloadDir
	tmpDir = _tmpDir
	comic_center.ResetAll()
	downloadAndExportPath = loadDownloadAndExportPath()
	downloadThreadCount = max(1, loadDownloadThreadCount())
	downloadComicCount = loadDownloadComicCount()
	downloadRunning = true
	downloadBackground()
}

func remotePath(path string) string {
	return path2.Join(remoteDir, path)
}

func downloadPath(path string) string {
	return path2.Join(downloadDir, path)
}

func saveProperty(params string) error {
	var paramsStruct struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	return properties.SaveProperty(paramsStruct.Name, paramsStruct.Value)
}

func loadProperty(params string) (string, error) {
	var paramsStruct struct {
		Name         string `json:"name"`
		DefaultValue string `json:"defaultValue"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	return properties.LoadProperty(paramsStruct.Name, paramsStruct.DefaultValue)
}

func loadProperties(params string) (string, error) {
	var defaults map[string]string
	if err := json.Unmarshal([]byte(params), &defaults); err != nil {
		return "", err
	}
	values, err := properties.LoadProperties(defaults)
	if err != nil {
		return "", err
	}
	return serialize(values, nil)
}

func saveDownloadAndExportPath(value string) error {
	err := properties.SaveProperty("downloadAndExportPath", value)
	if err == nil {
		downloadMu.Lock()
		downloadAndExportPath = value
		downloadMu.Unlock()
	}
	return err
}

func loadDownloadAndExportPath() string {
	p, _ := properties.LoadProperty("downloadAndExportPath", "")
	return p
}

func saveDownloadThreadCount(value int) {
	strValue := strconv.Itoa(value)
	properties.SaveProperty("downloadThreadCount", strValue)
	downloadMu.Lock()
	defer downloadMu.Unlock()
	downloadThreadCount = max(1, value)
	notifyDownloadsLocked()
}

func loadDownloadThreadCount() int {
	count, err := properties.LoadProperty("downloadThreadCount", "2")
	if err != nil {
		return 1
	}
	i, err := strconv.Atoi(count)
	if err != nil {
		return 1
	}
	return i
}

func saveDownloadComicCount(value int) {
	strValue := strconv.Itoa(value)
	properties.SaveProperty("downloadComicCount", strValue)
	downloadMu.Lock()
	defer downloadMu.Unlock()
	downloadComicCount = max(1, min(value, maxComicWorkers))
	notifyDownloadsLocked()
}

func loadDownloadComicCount() int {
	count, err := properties.LoadProperty("downloadComicCount", "1")
	if err != nil {
		return 1
	}
	i, err := strconv.Atoi(count)
	if err != nil {
		return 1
	}
	if i < 1 {
		return 1
	}
	return i
}

func setSwitchAddress(nSwitchAddress string) error {
	num, err := strconv.Atoi(nSwitchAddress)
	if err != nil {
		return err
	}
	err = properties.SaveIntProperty("switchAddress", num)
	if err != nil {
		return err
	}
	clientMu.Lock()
	switchAddress = num
	clientMu.Unlock()
	return nil
}

func getSwitchAddress() (string, error) {
	clientMu.RLock()
	defer clientMu.RUnlock()
	return strconv.Itoa(switchAddress), nil
}

func setImageSwitchAddress(nSwitchAddress string) error {
	num, err := strconv.Atoi(nSwitchAddress)
	if err != nil {
		return err
	}
	err = properties.SaveIntProperty("imageSwitchAddress", num)
	if err != nil {
		return err
	}
	clientMu.Lock()
	imageSwitchAddress = num
	clientMu.Unlock()
	return nil
}

func getImageSwitchAddress() (string, error) {
	clientMu.RLock()
	defer clientMu.RUnlock()
	return strconv.Itoa(imageSwitchAddress), nil
}

func setProxy(value string) error {
	err := properties.SaveProxy(value)
	if err != nil {
		return err
	}
	changeProxyUrl(value)
	return nil
}

func getProxy() (string, error) {
	return properties.LoadProxy()
}

func setUsername(value string) error {
	return properties.SaveUsername(value)
}

func getUsername() (string, error) {
	return properties.LoadUsername()
}

func setPassword(value string) error {
	return properties.SavePassword(value)
}

func getPassword() (string, error) {
	return properties.LoadPassword()
}

func setClientToken(token string) {
	clientMu.Lock()
	client.Token = token
	clientMu.Unlock()
	downloadMu.Lock()
	defer downloadMu.Unlock()
	clear(awaitingLogin)
	notifyDownloadsLocked()
}

func preLogin() (string, error) {
	token, _ := properties.LoadToken()
	tokenTime, _ := properties.LoadTokenTime()
	if token != "" && tokenTime > 0 {
		if utils.Timestamp()-(1000*60*60*24) < tokenTime {
			setClientToken(token)
			return "true", nil
		}
	}
	err := login()
	if err == nil {
		return "true", nil
	}
	return "false", nil
}

func login() error {
	username, _ := properties.LoadUsername()
	password, _ := properties.LoadPassword()
	if password == "" || username == "" {
		return errors.New(" 需要设定用户名和密码 ")
	}
	clientMu.RLock()
	auth := client
	clientMu.RUnlock()
	err := auth.Login(username, password)
	if err != nil {
		return err
	}
	setClientToken(auth.Token)
	properties.SaveToken(auth.Token)
	properties.SaveTokenTime(utils.Timestamp())
	return nil
}

func register(params string) error {
	var dto source.RegisterDto
	err := json.Unmarshal([]byte(params), &dto)
	if err != nil {
		return err
	}
	return client.Register(dto)
}

func clearToken() error {
	setClientToken("")
	properties.SaveTokenTime(0)
	properties.SaveToken("")
	return nil
}

func loadRemoteImage(params string, touch bool) (*comic_center.RemoteImage, error) {
	var ref struct {
		FileServer string
		Path       string
	}
	if err := json.Unmarshal([]byte(params), &ref); err != nil {
		return nil, err
	}
	server, path := ref.FileServer, ref.Path
	result, err, _ := remoteImageLoads.Do(server+"\x00"+path, func() (any, error) {
		cache := comic_center.FindRemoteImage(server, path)
		if cache == nil {
			return decodeAndSaveImage(server, path)
		}
		if touch && shouldTouchRemoteImage(cache) {
			go func(id uint) {
				if err := comic_center.UpdateTimeCacheImageTime(id); err != nil {
					println(err.Error())
				}
			}(cache.ID)
		}
		return cache, nil
	})
	if err != nil {
		return nil, err
	}
	return result.(*comic_center.RemoteImage), nil
}

func remoteImageData(params string) (string, error) {
	cache, err := loadRemoteImage(params, true)
	if err != nil {
		return "", err
	}
	display := DisplayImageData{
		FileSize:  cache.FileSize,
		Format:    cache.Format,
		Width:     cache.Width,
		Height:    cache.Height,
		FinalPath: remotePath(cache.LocalPath),
	}
	return serialize(&display, nil)
}

func remoteImagePreload(params string) error {
	_, err := loadRemoteImage(params, false)
	return err
}

func decodeAndSaveImage(fileServer string, path string) (*comic_center.RemoteImage, error) {
	buff, config, format, err := decodeConfigFromUrl(fileServer, path)
	if err != nil {
		println(fmt.Sprintf("decode error : %s/static/%s %s", fileServer, path, err.Error()))
		return nil, err
	}
	local :=
		fmt.Sprintf("%x",
			md5.Sum([]byte(fmt.Sprintf("%s$%s", fileServer, path))),
		)
	real := remotePath(local)
	err = ioutil.WriteFile(
		real,
		buff, os.FileMode(0600),
	)
	if err != nil {
		return nil, err
	}
	remote := comic_center.RemoteImage{
		FileServer: fileServer,
		Path:       path,
		FileSize:   int64(len(buff)),
		Format:     format,
		Width:      int32(config.Width),
		Height:     int32(config.Height),
		LocalPath:  local,
	}
	err = comic_center.SaveRemoteImage(&remote)
	return &remote, err
}

func downloadImagePath(path string) (string, error) {
	return downloadPath(path), nil
}

func createDownload(params string) error {
	var paramsStruct struct {
		Comic  comic_center.ComicDownload     `json:"comic"`
		EpList []comic_center.ComicDownloadEp `json:"epList"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	comic := paramsStruct.Comic
	epList := paramsStruct.EpList
	if comic.Title == "" || len(epList) == 0 {
		return errors.New("params error")
	}
	err := comic_center.CreateDownload(&comic, &epList)
	if err != nil {
		return err
	}
	// 创建文件夹
	utils.Mkdir(downloadPath(comic.ID))
	// 复制图标
	downloadComicLogo(&comic)
	notifyDownloads()
	return nil
}

func downloadComicLogo(comic *comic_center.ComicDownload) {
	lock := utils.HashLock(fmt.Sprintf("%s$%s", comic.ThumbFileServer, comic.ThumbPath))
	lock.Lock()
	defer lock.Unlock()
	buff, image, format, err := decodeFromCache(comic.ThumbFileServer, comic.ThumbPath)
	if err != nil {
		buff, image, format, err = decodeFromUrl(comic.ThumbFileServer, comic.ThumbPath)
	}
	if err == nil {
		comicLogoPath := path2.Join(comic.ID, "logo")
		ioutil.WriteFile(downloadPath(comicLogoPath), buff, utils.CreateFileMode)
		comic_center.UpdateDownloadLogo(
			comic.ID,
			int64(len(buff)),
			format,
			int32(image.Bounds().Dx()),
			int32(image.Bounds().Dy()),
			comicLogoPath,
		)
		comic.ThumbFileSize = int64(len(buff))
		comic.ThumbFormat = format
		comic.ThumbWidth = int32(image.Bounds().Dx())
		comic.ThumbHeight = int32(image.Bounds().Dy())
		comic.ThumbLocalPath = comicLogoPath
	}
	if err != nil {
		println(err.Error())
	}
}

func addDownload(params string) error {
	var paramsStruct struct {
		Comic  comic_center.ComicDownload     `json:"comic"`
		EpList []comic_center.ComicDownloadEp `json:"epList"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	comic := paramsStruct.Comic
	epList := paramsStruct.EpList
	if comic.Title == "" || len(epList) == 0 {
		return errors.New("params error")
	}
	if err := comic_center.AddDownload(&comic, &epList); err != nil {
		return err
	}
	notifyDownloads()
	return nil
}

func deleteDownloadComic(comicId string) error {
	downloadMu.Lock()
	defer downloadMu.Unlock()
	err := comic_center.Deleting(comicId)
	if err != nil {
		return err
	}
	if claimedComics[comicId] {
		deletingComics[comicId] = true
	}
	notifyDownloadsLocked()
	return nil
}

func loadDownloadComic(comicId string) (string, error) {
	download, err := comic_center.FindComicDownloadById(comicId)
	if err != nil {
		return "", err
	}
	if download == nil {
		return "", nil
	}
	comic_center.ViewComic(comicId) // VIEW
	return serialize(download, err)
}

// Resolve each cover once per page. Keep the relative path for older clients.
func resolveDownloadCovers(cards []comic_center.DownloadCard) {
	for i := range cards {
		if cards[i].ThumbLocalPath != "" {
			cards[i].ThumbFilePath = downloadPath(cards[i].ThumbLocalPath)
		}
	}
}

func allDownloads(params string) (string, error) {
	var filter struct {
		Search         string   `json:"search"`
		CustomFolder   string   `json:"customFolder"`
		PageSize       int      `json:"pageSize"`
		ExportableOnly bool     `json:"exportableOnly"`
		IDs            []string `json:"ids"`
	}
	if params != "" {
		if err := json.Unmarshal([]byte(params), &filter); err != nil {
			return "", err
		}
	}
	if filter.IDs != nil {
		if filter.PageSize != 0 {
			return "", errors.New("use either ids or pageSize")
		}
		cards, err := comic_center.ListDownloadCards(filter.IDs)
		if err != nil {
			return "", err
		}
		resolveDownloadCovers(cards)
		return serialize(cards, nil)
	}
	if filter.PageSize != 0 {
		index, err := comic_center.ListDownloadIndex(filter.Search, filter.CustomFolder, filter.ExportableOnly, filter.PageSize)
		if err != nil {
			return "", err
		}
		resolveDownloadCovers(index.Items)
		return serialize(index, nil)
	}
	// Keep the original response for clients that request full records.
	return serialize(comic_center.FilterDownloads(filter.Search, filter.CustomFolder))
}

func downloadEpList(comicId string) (string, error) {
	return serialize(comic_center.ListDownloadEpByComicId(comicId))
}

func viewLogPage(params string) (string, error) {
	var paramsStruct struct {
		Offset int `json:"offset"`
		Limit  int `json:"limit"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	return serialize(comic_center.ViewLogPage(paramsStruct.Offset, paramsStruct.Limit))
}

func downloadPicturesByEpId(epId string) (string, error) {
	return serialize(comic_center.ListDownloadPictureByEpId(epId))
}

func getDownloadRunning() bool {
	downloadMu.Lock()
	defer downloadMu.Unlock()
	return downloadRunning
}

func setDownloadRunning(status bool) {
	downloadMu.Lock()
	defer downloadMu.Unlock()
	downloadRunning = status
	notifyDownloadsLocked()
}

func cleanNetworkCache() error {
	err := network_cache.RemoveAll()
	if err != nil {
		return err
	}
	notifyExport("清理结束")
	return nil
}

func cleanImageCache() error {
	notifyExport("清理图片缓存")
	err := comic_center.RemoveAllRemoteImage()
	if err != nil {
		return err
	}
	notifyExport("清理图片文件")
	os.RemoveAll(remoteDir)
	utils.Mkdir(remoteDir)
	notifyExport("清理结束")
	return nil
}

func clean() error {
	var err error
	notifyExport("清理网络缓存")
	err = network_cache.RemoveAll()
	if err != nil {
		return err
	}
	notifyExport("清理图片缓存")
	err = comic_center.RemoveAllRemoteImage()
	if err != nil {
		return err
	}
	notifyExport("清理图片文件")
	os.RemoveAll(remoteDir)
	utils.Mkdir(remoteDir)
	notifyExport("清理结束")
	return nil
}

func autoClean(expire int64) error {
	return autoCleanWithBatch(expire, 500)
}

func autoCleanWithBatch(expire int64, pageSize int) error {
	if pageSize < 1 {
		pageSize = 1
	}
	now := time.Now()
	earliest := now.Add(time.Second * time.Duration(0-expire))
	err := network_cache.RemoveEarliest(earliest)
	if err != nil {
		return err
	}
	deleted := false
	for true {
		images, err := comic_center.EarliestRemoteImage(earliest, pageSize)
		if err != nil {
			return err
		}
		if len(images) == 0 {
			if !deleted {
				return nil
			}
			return comic_center.VACUUM()
		}
		// delete data & remove pic
		err = comic_center.DeleteRemoteImages(images)
		if err != nil {
			return err
		}
		deleted = true
		for i := 0; i < len(images); i++ {
			err = os.Remove(remotePath(images[i].LocalPath))
			if err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

func storeViewEp(params string) error {
	var paramsStruct struct {
		ComicId     string `json:"comicId"`
		EpOrder     int    `json:"epOrder"`
		EpTitle     string `json:"epTitle"`
		PictureRank int    `json:"pictureRank"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	return comic_center.ViewEpAndPicture(
		paramsStruct.ComicId,
		paramsStruct.EpOrder,
		paramsStruct.EpTitle,
		paramsStruct.PictureRank,
	)
}

func loadView(comicId string) (string, error) {
	view, err := comic_center.LoadViewLog(comicId)
	if err != nil {
		return "", nil
	}
	if view != nil {
		b, err := json.Marshal(view)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	return "", nil
}

func convertImageToJPEG100(params string) error {
	var paramsStruct struct {
		Path string `json:"path"`
		Dir  string `json:"dir"`
	}
	err := json.Unmarshal([]byte(params), &paramsStruct)
	if err != nil {
		return err
	}
	_, i, _, err := decodeFromFile(paramsStruct.Path)
	if err != nil {
		return err
	}
	to := path2.Join(paramsStruct.Dir, path2.Base(paramsStruct.Path)+".jpg")
	stream, err := os.Create(to)
	if err != nil {
		return err
	}
	defer stream.Close()
	return jpeg.Encode(stream, i, &jpeg.Options{Quality: 100})
}

// 检查更新只能使用defaultHttpClient, 而不能使用pika的client, 否则会 "tls handshake failure"
// 使用带超时的客户端, 避免断网时挂起初始化
var defaultHttpClient = &http.Client{Timeout: time.Second * 10}

func defaultHttpClientGet(url string) (string, error) {
	rsp, err := defaultHttpClient.Get(url)
	if err != nil {
		return "", err
	}
	defer rsp.Body.Close()
	buff, err := ioutil.ReadAll(rsp.Body)
	if err != nil {
		return "", err
	}
	return string(buff), nil
}

func loadViewedList(params string) (string, error) {
	var ids []string
	err := json.Unmarshal([]byte(params), &ids)
	if err != nil {
		return "", err
	}
	viewedList := comic_center.ViewedList(ids)
	ids = make([]string, len(viewedList))
	for i, view := range viewedList {
		ids[i] = view.ID
	}
	return serialize(ids, nil)
}

func loadViews(params string) (string, error) {
	var ids []string
	if err := json.Unmarshal([]byte(params), &ids); err != nil {
		return "", err
	}
	return serialize(comic_center.ViewedList(ids), nil)
}

func FlatInvoke(method string, params string) (string, error) {
	if debugFlatInvoke {
		println("FLATINVOKE >>>", method, "|", truncateStr(params, 60))
	}
	defer func() {
		if debugFlatInvoke {
			println("FLATINVOKE <<<", method)
		}
	}()
	switch method {
	case "saveProperty":
		return "", saveProperty(params)
	case "loadProperty":
		return loadProperty(params)
	case "loadProperties":
		return loadProperties(params)
	case "setSwitchAddress":
		return "", setSwitchAddress(params)
	case "getSwitchAddress":
		return getSwitchAddress()
	case "setImageSwitchAddress":
		return "", setImageSwitchAddress(params)
	case "getImageSwitchAddress":
		return getImageSwitchAddress()
	case "setProxy":
		return "", setProxy(params)
	case "getProxy":
		return getProxy()
	case "setUsername":
		return "", setUsername(params)
	case "setPassword":
		return "", setPassword(params)
	case "getUsername":
		return getUsername()
	case "getPassword":
		return getPassword()
	case "preLogin":
		return preLogin()
	case "login":
		return "", login()
	case "register":
		return "", register(params)
	case "clearToken":
		return "", clearToken()
	case "userProfile":
		return userProfile()
	case "punchIn":
		return punchIn()
	case "categories":
		return categories()
	case "comics":
		return comics(params)
	case "searchComics":
		return searchComics(params)
	case "randomComics":
		return randomComics()
	case "leaderboard":
		return leaderboard(params)
	case "comicInfo":
		return comicInfo(params)
	case "comicEpPage":
		return epPage(params)
	case "comicPicturePageWithQuality":
		return comicPicturePageWithQuality(params)
	case "switchLike":
		return switchLike(params)
	case "switchFavourite":
		return switchFavourite(params)
	case "favouriteComics":
		return favouriteComics(params)
	case "recommendation":
		return recommendation(params)
	case "comments":
		return comments(params)
	case "commentChildren":
		return commentChildren(params)
	case "myComments":
		return myComments(params)
	case "postComment":
		return postComment(params)
	case "postChildComment":
		return postChildComment(params)
	case "game":
		return game(params)
	case "games":
		return games(params)
	case "gameComments":
		return gameComments(params)
	case "postGameComment":
		return postGameComment(params)
	case "gameCommentChildren":
		return gameCommentChildren(params)
	case "switchLikeGameComment":
		return switchLikeGameComment(params)
	case "postGameChildComment":
		return postGameChildComment(params)
	case "viewLogPage":
		return viewLogPage(params)
	case "viewComic":
		return "", viewComic(params)
	case "clearAllViewLog":
		comic_center.ClearAllViewLog()
		return "", nil
	case "deleteViewLog":
		comic_center.DeleteViewLog(params)
		return "", nil
	case "mergeHistoriesFromLocal":
		return "", mergeHistoriesFromLocal(params)
	case "mergeHistoriesFromWebDav":
		return "", mergeHistoriesFromWebDav(params)
	case "mergeLocalFavoritesFromWebDav":
		return "", mergeLocalFavoritesFromWebDav(params)
	case "allCustomFolders":
		if params == "downloads" {
			return serialize(comic_center.DownloadFolders())
		}
		return allCustomFolders()
	case "createLocalFavoriteFolder":
		return createLocalFavoriteFolder(params)
	case "updateLocalFavoriteFolder":
		return "", updateLocalFavoriteFolder(params)
	case "deleteLocalFavoriteFolder":
		return "", deleteLocalFavoriteFolder(params)
	case "listLocalFavoriteFolders":
		return listLocalFavoriteFolders()
	case "countLocalFavoriteFolders":
		return countLocalFavoriteFolders()
	case "getLocalFavoriteFolder":
		return getLocalFavoriteFolder(params)
	case "listLocalFavoriteComics":
		return listLocalFavoriteComics(params)
	case "listAllLocalFavoriteComics":
		return listAllLocalFavoriteComics()
	case "addLocalFavoriteComic":
		return "", addLocalFavoriteComic(params)
	case "removeLocalFavoriteComic":
		return "", removeLocalFavoriteComic(params)
	case "moveLocalFavoriteComics":
		return "", moveLocalFavoriteComics(params)
	case "addSubscribed":
		return "", addSubscribed(params)
	case "removeSubscribed":
		return "", removeSubscribed(params)
	case "allSubscribed":
		return allSubscribed()
	case "loadSubscribed":
		return loadSubscribed(params)
	case "removeAllSubscribed":
		return "", removeAllSubscribed()
	case "updateSubscribed":
		return "", updateSubscribed()
	case "updateSubscribedForce":
		return "", updateSubscribedForce()
	case "cleanNetworkCache":
		return "", cleanNetworkCache()
	case "cleanImageCache":
		return "", cleanImageCache()
	case "clean":
		return "", clean()
	case "autoClean":
		expire, err := strconv.ParseInt(params, 10, 64)
		if err != nil {
			return "", err
		}
		return "", autoClean(expire)
	case "storeViewEp":
		return "", storeViewEp(params)
	case "loadView":
		return loadView(params)
	case "downloadRunning":
		return strconv.FormatBool(getDownloadRunning()), nil
	case "setDownloadRunning":
		b, e := strconv.ParseBool(params)
		if e != nil {
			return "", e
		}
		setDownloadRunning(b)
		return "", nil
	case "createDownload":
		return "", createDownload(params)
	case "addDownload":
		return "", addDownload(params)
	case "loadDownloadComic":
		return loadDownloadComic(params)
	case "allDownloads":
		return allDownloads(params)
	case "deleteDownloadComic":
		return "", deleteDownloadComic(params)
	case "downloadEpList":
		return downloadEpList(params)
	case "downloadPicturesByEpId":
		return downloadPicturesByEpId(params)
	case "resetAllDownloads":
		if err := comic_center.ResetAll(); err != nil {
			return "", err
		}
		notifyDownloads()
		return "", nil
	case "exportComicDownload":
		return exportComicDownload(params)
	case "exportComicDownloadToJPG":
		return "", exportComicDownloadToJPG(params)
	case "exportComicDownloadToPkz":
		return "", exportComicDownloadToPkz(params)
	case "exportComicDownloadToPki":
		return "", exportComicDownloadToPki(params)
	case "exportAnyComicDownloadsToPki":
		return "", exportAnyComicDownloadsToPki(params)
	case "exportAnyComicDownloadsToZip":
		return "", exportAnyComicDownloadsToZip(params)
	case "exportComicDownloadJpegZip":
		return "", exportComicDownloadJpegZip(params)
	case "exportComicDownloadToCbzsZip":
		return "", exportComicDownloadToCbzsZip(params)
	case "exportComicDownloadToEpub":
		return "", exportComicDownloadToEpub(params)
	case "exportComicDownloadToPDF":
		return "", exportComicDownloadToPDF(params)
	case "exportComicDownloadToPDFFolder":
		return "", exportComicDownloadToPDFFolder(params)
	case "exportComicJpegsEvenNotFinish":
		return "", exportComicJpegsEvenNotFinish(params)
	case "importComicDownloadDir":
		return "", importComicDownloadDir(params)
	case "importComicDownloadPki":
		return "", importComicDownloadPki(params)
	case "pkzInfo":
		return pkzInfo(params)
	case "loadPkzFile":
		return loadPkzFile(params)
	case "viewPkz":
		return "", viewPkz(params)
	case "viewPkzComic":
		return "", viewPkzComic(params)
	case "viewPkzEpAndPicture":
		return "", viewPkzEpAndPicture(params)
	case "pkzComicViewLogs":
		return pkzComicViewLogs(params)
	case "pkzComicViewLogByPkzNameAndId":
		return pkzComicViewLogByPkzNameAndId(params)
	case "exportComicUsingSocket":
		i, e := exportComicUsingSocket(params)
		return fmt.Sprintf("%d", i), e
	case "exportComicUsingSocketExit":
		return "", exportComicUsingSocketExit()
	case "importComicDownload":
		return "", importComicDownload(params)
	case "importComicDownloadUsingSocket":
		return "", importComicDownloadUsingSocket(params)
	case "remoteImageData":
		return remoteImageData(params)
	case "remoteImagePreload":
		return "", remoteImagePreload(params)
	case "clientIpSet":
		return clientIpSet()
	case "downloadImagePath":
		return downloadImagePath(params)
	case "downloadGame":
		return downloadGame(params)
	case "convertImageToJPEG100":
		return "", convertImageToJPEG100(params)
	case "loadDownloadAndExportPath":
		return loadDownloadAndExportPath(), nil
	case "saveDownloadAndExportPath":
		return "", saveDownloadAndExportPath(params)
	case "saveDownloadThreadCount":
		i, e := strconv.Atoi(params)
		if e != nil {
			return "", e
		}
		saveDownloadThreadCount(i)
		return "", nil
	case "loadDownloadThreadCount":
		return strconv.Itoa(loadDownloadThreadCount()), nil
	case "saveDownloadComicCount":
		i, e := strconv.Atoi(params)
		if e != nil {
			return "", e
		}
		saveDownloadComicCount(i)
		return "", nil
	case "loadDownloadComicCount":
		return strconv.Itoa(loadDownloadComicCount()), nil
	case "switchLikeComment":
		return switchLikeComment(params)
	case "updatePassword":
		return updatePassword(params)
	case "updateSlogan":
		return updateSlogan(params)
	case "updateAvatar":
		return updateAvatar(params)
	case "defaultHttpClientGet":
		return defaultHttpClientGet(params)
	case "loadViewedList":
		return loadViewedList(params)
	case "loadViews":
		return loadViews(params)
	case "collections":
		return collections(params)
	case "downloadAll":
		return "", downloadAll(params)
	case "syncAutoDownloadFavorites":
		return syncAutoDownloadFavorites(params)
	case "moveDownloadComic":
		return "", moveDownloadComic(params)
	case "loadDownloadCachePath":
		return loadDownloadCachePath()
	case "saveDownloadCachePath":
		return "", saveDownloadCachePath(params)
	case "getHomeDir":
		return getHomeDir()
	case "mkdirs":
		return "", mkdirs(params)
	case "getUseApiClientLoadImage":
		return getUseApiClientLoadImage()
	case "setUseApiClientLoadImage":
		return "", setUseApiClientLoadImage(params)
	case "leaderboardOfKnight":
		return leaderboardOfKnight()
	case "getLocalFavoriteComic":
		return getLocalFavoriteComic(params)
	case "getLocalFavoriteComics":
		return getLocalFavoriteComics(params)
	case "reloadSwitchAddress":
		return "", reloadSwitchAddress()
	case "resetSwitchAddress":
		return "", resetSwitchAddress()
	case "ping":
		return ping(params)
	case "pingImg":
		return pingImg(params)
	case "configLinks":
		return configLinks()
	case "appConfig":
		return appConfig()
	case "proInfoAll":
		return proInfoAll()
	case "reloadPro":
		return "", reloadPro()
	case "inputCdKey":
		return "", inputCdKey(params)
	case "setPatAccessKey":
		return "", setPatAccessKey(params)
	case "reloadPatAccount":
		return "", reloadPatAccount()
	case "bindThisAccount":
		return "", bindThisAccount()
	case "clearPat":
		return "", clearPat()
	case "forgotPassword":
		return forgotPassword(params)
	case "resetPassword":
		return resetPassword(params)
	case "importComicViewFormOff":
		return "", importComicViewFormOff(params)
	case "startWebServer":
		return "", startWebServer()
	case "stopWebServer":
		return "", stopWebServer()
	}
	return "", errors.New("method not found : " + method)
}
