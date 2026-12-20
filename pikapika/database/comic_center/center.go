package comic_center

import (
	"errors"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"path"
	"pikapika/pikapika/utils"
	"sync"
	"time"
)

var mutex = sync.RWMutex{}
var db *gorm.DB

func InitDBConnect(databaseDir string) {
	mutex.Lock()
	defer mutex.Unlock()
	var err error
	db, err = utils.OpenSQLite(path.Join(databaseDir, "comic_center.db"))
	if err != nil {
		panic("failed to connect database")
	}
	db.AutoMigrate(&ComicView{})
	db.AutoMigrate(&RemoteImage{})
	db.AutoMigrate(&ComicDownload{})
	db.AutoMigrate(&ComicDownloadEp{})
	db.AutoMigrate(&ComicDownloadPicture{})
	db.AutoMigrate(&ComicSubscribe{})
}

func Transaction(t func(tx *gorm.DB) error) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Transaction(t)
}

func NoLockActionViewComicUpdateInfoDB(view *ComicView, db *gorm.DB) error {
	view.LastViewTime = time.Now()
	return db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"created_at",
			"updated_at",
			"title",
			"author",
			"pages_count",
			"eps_count",
			"finished",
			"categories",
			"thumb_original_name",
			"thumb_file_server",
			"thumb_path",
			"likes_count",
			"description",
			"chinese_team",
			"tags",
			"allow_download",
			"views_count",
			"is_favourite",
			"is_liked",
			"comments_count",
			"last_view_time",
		}),
	}).Create(view).Error
}

func ViewComicUpdateInfo(view *ComicView) error {
	mutex.Lock()
	defer mutex.Unlock()
	return NoLockActionViewComicUpdateInfoDB(view, db)
}

func ViewComic(comicId string) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Model(&ComicView{}).Where(
		"id = ?", comicId,
	).Update(
		"last_view_time",
		time.Now(),
	).Error
}

func ViewComicUpdateFavourite(comicId string, favourite bool) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Model(&ComicView{}).Where(
		"id = ?", comicId,
	).Update(
		"is_favourite",
		favourite,
	).Error
}

func ViewComicUpdateLike(comicId string, like bool) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Model(&ComicView{}).Where(
		"id = ?", comicId,
	).Update(
		"is_liked",
		like,
	).Error
}

func ViewEpAndPicture(comicId string, epOrder int, epTitle string, pictureRank int) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Model(&ComicView{}).Where("id", comicId).Updates(
		map[string]interface{}{
			"last_view_time":         time.Now(),
			"last_view_ep_order":     epOrder,
			"last_view_ep_title":     epTitle,
			"last_view_picture_rank": pictureRank,
		},
	).Error
}

func LoadViewLog(comicId string) (*ComicView, error) {
	mutex.RLock()
	defer mutex.RUnlock()
	var view ComicView
	err := db.First(&view, "id = ?", comicId).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &view, nil
}

func FindRemoteImage(fileServer string, path string) *RemoteImage {
	mutex.RLock()
	defer mutex.RUnlock()
	var remoteImage RemoteImage
	err := db.First(&remoteImage, "file_server = ? AND path = ?", fileServer, path).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil
		} else {
			panic(err)
		}
	}
	return &remoteImage
}

func SaveRemoteImage(remote *RemoteImage) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "file_server"}, {Name: "path"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"updated_at",
			"file_size",
			"format",
			"width",
			"height",
			"local_path",
		}),
	}).Create(remote).Error
}

func CreateDownload(comic *ComicDownload, epList *[]ComicDownloadEp) error {
	mutex.Lock()
	defer mutex.Unlock()
	comic.SelectedEpCount = int32(len(*epList))
	return db.Transaction(func(tx *gorm.DB) error {
		err := tx.Create(comic).Error
		if err != nil {
			return err
		}
		for _, ep := range *epList {
			err := tx.Create(&ep).Error
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func AddDownload(comic *ComicDownload, epList *[]ComicDownloadEp) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Transaction(func(tx *gorm.DB) error {
		// 漫画必须存在, 否则不产生孤儿章节
		var exist ComicDownload
		err := tx.Where("id = ?", comic.ID).First(&exist).Error
		if err != nil {
			if err == gorm.ErrRecordNotFound {
				return errors.New("comic not found: " + comic.ID)
			}
			return err
		}
		err = tx.Model(comic).Where("id = ?", comic.ID).Updates(map[string]interface{}{
			"created_at":          comic.CreatedAt,
			"updated_at":          comic.UpdatedAt,
			"title":               comic.Title,
			"author":              comic.Author,
			"pages_count":         comic.PagesCount,
			"eps_count":           comic.EpsCount,
			"finished":            comic.Finished,
			"categories":          comic.Categories,
			"thumb_original_name": comic.ThumbOriginalName,
			"thumb_file_server":   comic.ThumbFileServer,
			"thumb_path":          comic.ThumbPath,
			"description":         comic.Description,
			"chinese_team":        comic.ChineseTeam,
			"tags":                comic.Tags,
			"download_finished":   false, // restart
			"download_failed":     false,
		}).Error
		if err != nil {
			return err
		}
		err = tx.Exec(
			"UPDATE comic_downloads SET eps_count = MAX(eps_count, selected_ep_count + ?), selected_ep_count = selected_ep_count + ? WHERE id = ?",
			len(*epList), len(*epList), comic.ID,
		).Error
		if err != nil {
			return err
		}
		for _, ep := range *epList {
			err := tx.Create(&ep).Error
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func UpdateDownloadLogo(comicId string, fileSize int64, format string, width int32, height int32, localPath string) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Model(&ComicDownload{}).Where("id = ?", comicId).Updates(map[string]interface{}{
		"thumb_file_size":  fileSize,
		"thumb_format":     format,
		"thumb_width":      width,
		"thumb_height":     height,
		"thumb_local_path": localPath,
	}).Error
}

func FindComicDownloadById(comicId string) (*ComicDownload, error) {
	mutex.Lock()
	defer mutex.Unlock()
	var download ComicDownload
	err := db.First(&download, "id = ?", comicId).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &download, nil
}

func ListDownloadEpByComicId(comicId string) ([]ComicDownloadEp, error) {
	mutex.Lock()
	defer mutex.Unlock()
	var epList []ComicDownloadEp
	err := db.Where("comic_id = ?", comicId).Order("ep_order ASC").Find(&epList).Error
	return epList, err
}

func ListDownloadPictureByEpId(epId string) ([]ComicDownloadPicture, error) {
	mutex.Lock()
	defer mutex.Unlock()
	var pictureList []ComicDownloadPicture
	err := db.Where("ep_id = ?", epId).Order("rank_in_ep ASC").Find(&pictureList).Error
	return pictureList, err
}

func AllDownloads() (*[]ComicDownload, error) {
	return FilterDownloads("", "")
}

func FilterDownloads(search, folder string) (*[]ComicDownload, error) {
	mutex.RLock()
	defer mutex.RUnlock()
	downloads := []ComicDownload{}
	err := downloadQuery(search, folder).Select("comic_downloads.*").Scan(&downloads).Error
	return &downloads, err
}

func DownloadFolders() ([]string, error) {
	mutex.RLock()
	defer mutex.RUnlock()
	names := []string{}
	err := db.Model(&ComicDownload{}).Where("custom_folder <> ?", "").
		Distinct().Order("custom_folder").Pluck("custom_folder", &names).Error
	return names, err
}

func LoadFirstNeedDownload() (*ComicDownload, error) {
	mutex.Lock()
	defer mutex.Unlock()
	var download ComicDownload
	err := db.First(&download, "download_failed = 0 AND pause = 0 AND deleting = 0 AND download_finished = 0").Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &download, nil
}

func LoadFirstNeedDownloadEp(comicId string) (*ComicDownloadEp, error) {
	mutex.Lock()
	defer mutex.Unlock()
	var ep ComicDownloadEp
	err := db.First(
		&ep,
		" comic_id = ? AND download_failed = 0 AND download_finished = 0 AND fetched_pictures = 1",
		comicId,
	).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &ep, nil
}

// LoadNeedDownloadPictures 根据EP.ID获取需要下载的图片
func LoadNeedDownloadPictures(epId string, limit int) (*[]ComicDownloadPicture, error) {
	mutex.Lock()
	defer mutex.Unlock()
	var pictures []ComicDownloadPicture
	err := db.Where("ep_id = ? AND download_failed = 0 AND download_finished = 0", epId).
		Order("rank_in_ep ASC").Limit(limit).Find(&pictures).Error
	return &pictures, err
}

func FetchPictures(comicId string, epId string, list *[]ComicDownloadPicture) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Transaction(func(tx *gorm.DB) error {
		// 章节必须存在, 否则不产生孤儿图片
		var epExist ComicDownloadEp
		err := tx.Where("id = ?", epId).First(&epExist).Error
		if err != nil {
			if err == gorm.ErrRecordNotFound {
				return errors.New("ep not found: " + epId)
			}
			return err
		}
		var rankInEp int32
		for _, picture := range *list {
			rankInEp = rankInEp + 1
			picture.RankInEp = rankInEp
			err := tx.Create(&picture).Error
			if err != nil {
				return err
			}
		}
		err = tx.Model(&ComicDownloadEp{}).Where("id = ?", epId).Updates(map[string]interface{}{
			"fetched_pictures":       true,
			"selected_picture_count": len(*list),
		}).Error
		if err != nil {
			return err
		}
		return tx.Exec(
			"UPDATE comic_downloads SET selected_picture_count = selected_picture_count + ? WHERE id = ?",
			len(*list), comicId,
		).Error
	})
}

// FinalizeDownload checks all episodes under the same lock as AddDownload.
// A nil result leaves the comic in the queue for a new or reset episode.
func FinalizeDownload(comicID string) (*ComicDownload, error) {
	mutex.Lock()
	defer mutex.Unlock()
	var eps []ComicDownloadEp
	if err := db.Select("download_finished", "download_failed").Where("comic_id = ?", comicID).Find(&eps).Error; err != nil {
		return nil, err
	}
	failed := false
	for _, ep := range eps {
		if !ep.DownloadFinished && !ep.DownloadFailed {
			return nil, nil
		}
		failed = failed || ep.DownloadFailed
	}
	fields := map[string]any{"download_finished": !failed, "download_failed": failed}
	if !failed {
		fields["download_finished_time"] = time.Now()
	}
	result := db.Model(&ComicDownload{}).Where("id = ? AND deleting = 0", comicID).Updates(fields)
	if result.Error != nil || result.RowsAffected == 0 {
		return nil, result.Error
	}
	var comic ComicDownload
	if err := db.First(&comic, "id = ?", comicID).Error; err != nil {
		return nil, err
	}
	return &comic, nil
}

func DownloadFailed(comicId string) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Model(&ComicDownload{}).Where("id = ?", comicId).Update("download_failed", true).Error
}

func DownloadSuccess(comicId string) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Model(&ComicDownload{}).Where("id = ?", comicId).Updates(map[string]interface{}{
		"download_finished":      true,
		"download_finished_time": time.Now(),
	}).Error
}

func EpFailed(epId string) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Model(&ComicDownloadEp{}).Where("id = ?", epId).Update("download_failed", true).Error
}

func EpSuccess(comicId string, epId string) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Transaction(func(tx *gorm.DB) error {
		err := tx.Model(&ComicDownloadEp{}).Where("id = ?", epId).Updates(map[string]interface{}{
			"download_finished":      true,
			"download_finished_time": time.Now(),
		}).Error
		if err != nil {
			return err
		}
		return tx.Exec(
			"UPDATE comic_downloads SET download_ep_count = download_ep_count + 1 WHERE id = ?",
			comicId,
		).Error
	})
}

func PictureFailed(pictureId string) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Model(&ComicDownloadPicture{}).Where("id = ?", pictureId).Update("download_failed", true).Error
}

func PictureSuccess(
	comicId string, epId string, pictureId string,
	fileSize int64, format string, width int32, height int32, localPath string,
) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Transaction(func(tx *gorm.DB) error {
		err := tx.Model(&ComicDownloadPicture{}).Where("id = ?", pictureId).Updates(map[string]interface{}{
			"file_size":              fileSize,
			"format":                 format,
			"width":                  width,
			"height":                 height,
			"local_path":             localPath,
			"download_finished":      true,
			"download_finished_time": time.Now(),
		}).Error
		if err != nil {
			return err
		}
		err = tx.Exec(
			"UPDATE comic_download_eps SET download_picture_count = download_picture_count + 1 WHERE id = ?",
			epId,
		).Error
		if err != nil {
			return err
		}
		return tx.Exec(
			"UPDATE comic_downloads SET download_picture_count = download_picture_count + 1 WHERE id = ?",
			comicId,
		).Error
	})
}

func ResetAll() error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Transaction(func(tx *gorm.DB) error {
		// Queue queries require zero. Include NULL flags from older databases.
		for _, model := range []any{&ComicDownload{}, &ComicDownloadEp{}, &ComicDownloadPicture{}} {
			if err := tx.Model(model).Where("download_failed IS NOT 0").
				Update("download_failed", false).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func ViewLogPage(offset int, limit int) (*[]ComicView, error) {
	mutex.RLock()
	defer mutex.RUnlock()
	var list []ComicView
	err := db.Offset(offset).Limit(limit).Order("last_view_time DESC").Find(&list).Error
	return &list, err
}

func ClearAllViewLog() {
	mutex.Lock()
	defer mutex.Unlock()
	db.Unscoped().Where("1 = 1").Delete(&ComicView{})
}

func DeleteViewLog(id string) {
	mutex.Lock()
	defer mutex.Unlock()
	db.Unscoped().Where("id = ?", id).Delete(&ComicView{})
}

func DeletingComic() (*ComicDownload, error) {
	mutex.Lock()
	defer mutex.Unlock()
	var download ComicDownload
	err := db.First(&download, "deleting = 1").Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	return &download, err
}

func TrueDelete(comicId string) error {
	mutex.Lock()
	defer mutex.Unlock()
	err := db.Transaction(func(tx *gorm.DB) error {
		err := tx.Unscoped().Delete(&ComicDownload{}, "id = ?", comicId).Error
		if err != nil {
			return err
		}
		err = tx.Unscoped().Delete(&ComicDownloadEp{}, "comic_id = ?", comicId).Error
		if err != nil {
			return err
		}
		err = tx.Unscoped().Delete(&ComicDownloadPicture{}, "comic_id = ?", comicId).Error
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	return db.Raw("VACUUM").Error
}

func Deleting(comicId string) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Model(&ComicDownload{}).Where("id = ?", comicId).Updates(map[string]interface{}{
		"deleting": true,
	}).Error
}

func RemoveAllRemoteImage() error {
	mutex.Lock()
	defer mutex.Unlock()
	err := db.Unscoped().Delete(&RemoteImage{}, "1 = 1").Error
	if err != nil {
		return err
	}
	return db.Raw("VACUUM").Error
}

func EarliestRemoteImage(earliest time.Time, pageSize int) ([]RemoteImage, error) {
	mutex.RLock()
	defer mutex.RUnlock()
	var images []RemoteImage
	err := db.Where("strftime('%s',updated_at) < strftime('%s',?)", earliest).
		Order("updated_at").Limit(pageSize).Find(&images).Error
	return images, err
}

func DeleteRemoteImages(images []RemoteImage) error {
	mutex.Lock()
	defer mutex.Unlock()
	if len(images) == 0 {
		return nil
	}
	ids := make([]uint, len(images))
	for i := 0; i < len(images); i++ {
		ids[i] = images[i].ID
	}
	return db.Unscoped().Model(&RemoteImage{}).Delete("id in ?", ids).Error
}

func DownloadInfo(comicId string) (*ComicDownload, error) {
	mutex.RLock()
	defer mutex.RUnlock()
	var download ComicDownload
	err := db.First(&download, "id = ?", comicId).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &download, nil
}

func UpdateTimeCacheImageTime(id uint) error {
	now := time.Now()
	mutex.Lock()
	defer mutex.Unlock()
	return db.Model(&RemoteImage{}).Where("id = ?", id).Update("updated_at", now).Error
}

func ViewedList(ids []string) (viewedList []ComicView) {
	mutex.RLock()
	defer mutex.RUnlock()
	err := db.Find(&viewedList, ids).Error
	if err != nil {
		panic(err)
	}
	return
}

func VACUUM() error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Raw("VACUUM").Error
}

// AllViewLogs 返回全部浏览记录
func AllViewLogs() ([]ComicView, error) {
	mutex.Lock()
	defer mutex.Unlock()
	var views []ComicView
	err := db.Order("last_view_time DESC").Find(&views).Error
	if err != nil {
		return nil, err
	}
	return views, nil
}

// MergeViewLog 合并一条浏览记录, 保留更新的最后浏览时间
func MergeViewLog(view *ComicView) error {
	mutex.Lock()
	defer mutex.Unlock()
	var exist ComicView
	err := db.Where("id = ?", view.ID).First(&exist).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return db.Create(view).Error
	}
	if err != nil || !view.LastViewTime.After(exist.LastViewTime) {
		return err
	}
	// A sync must preserve the original reading time and zero-based page rank.
	merged := *view
	merged.CreatedAt = exist.CreatedAt
	if merged.LastViewEpOrder == 0 && exist.LastViewEpOrder > 0 {
		merged.LastViewEpOrder = exist.LastViewEpOrder
		merged.LastViewEpTitle = exist.LastViewEpTitle
		merged.LastViewPictureRank = exist.LastViewPictureRank
	}
	return db.Model(&exist).Select("*").UpdateColumns(&merged).Error
}

// MoveDownloadToFolder 批量移动下载到自定义文件夹
func MoveDownloadToFolder(comicIdList []string, customFolder string) error {
	mutex.Lock()
	defer mutex.Unlock()
	return db.Model(&ComicDownload{}).
		Where("id IN ?", comicIdList).
		Update("custom_folder", customFolder).Error
}

// ReadViewLogsFromFile 从外部拷贝的 comic_center.db 读取浏览记录
func ReadViewLogsFromFile(dbPath string) ([]ComicView, error) {
	external, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	if err != nil {
		return nil, err
	}
	var views []ComicView
	err = external.Table("comic_views").Find(&views).Error
	if err != nil {
		return nil, err
	}
	return views, nil
}

// FindDownloadPictureByOrder 按章节序号和图片序号查找下载图片
func FindDownloadPictureByOrder(comicId string, epOrder int32, rankInEp int32) (*ComicDownloadPicture, error) {
	mutex.Lock()
	defer mutex.Unlock()
	var picture ComicDownloadPicture
	err := db.Where("comic_id = ? AND ep_order = ? AND rank_in_ep = ?", comicId, epOrder, rankInEp).First(&picture).Error
	if err != nil {
		return nil, err
	}
	return &picture, nil
}

// AllNeedDownload 返回所有待下载的漫画 (未完成且未暂停)
func AllNeedDownload() ([]ComicDownload, error) {
	mutex.Lock()
	defer mutex.Unlock()
	var comics []ComicDownload
	err := db.Where(
		"download_failed = 0 AND pause = 0 AND deleting = 0 AND download_finished = 0",
	).Order("id ASC").Find(&comics).Error
	if err != nil {
		return nil, err
	}
	return comics, nil
}
