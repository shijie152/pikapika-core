package comic_center

import (
	"errors"
	"strings"

	"gorm.io/gorm"
)

// DownloadCard contains only the fields that the download and export lists display.
type DownloadCard struct {
	ID                   string `json:"id"`
	Title                string `json:"title"`
	Author               string `json:"author"`
	Finished             bool   `json:"finished"`
	Categories           string `json:"categories"`
	ThumbFileServer      string `json:"thumbFileServer"`
	ThumbPath            string `json:"thumbPath"`
	ThumbLocalPath       string `json:"thumbLocalPath"`
	ThumbFilePath        string `gorm:"-" json:"thumbFilePath,omitempty"`
	SelectedPictureCount int32  `json:"selectedPictureCount"`
	DownloadPictureCount int32  `json:"downloadPictureCount"`
	DownloadFinished     bool   `json:"downloadFinished"`
	DownloadFailed       bool   `json:"downloadFailed"`
	Deleting             bool   `json:"deleting"`
}

type DownloadIndex struct {
	IDs   []string       `json:"ids"`
	Items []DownloadCard `json:"items"`
}

const maxDownloadPageSize = 128

func downloadQuery(search, folder string) *gorm.DB {
	query := db.Table("comic_downloads").
		Joins("LEFT JOIN comic_views ON comic_views.id = comic_downloads.id")
	if folder != "" {
		query = query.Where("comic_downloads.custom_folder = ?", folder)
	}
	if term := strings.TrimSpace(search); term != "" {
		query = query.Where("(instr(lower(comic_downloads.title), lower(?)) > 0 OR instr(lower(comic_downloads.author), lower(?)) > 0)", term, term)
	}
	return query.Order("comic_views.last_view_time DESC, comic_downloads.rowid ASC")
}

// ListDownloadIndex fixes the order for all pages so a change to reading history
// cannot shift cards between two page requests.
func ListDownloadIndex(search, folder string, exportableOnly bool, pageSize int) (*DownloadIndex, error) {
	if pageSize < 1 || pageSize > maxDownloadPageSize {
		return nil, errors.New("invalid download page size")
	}
	mutex.RLock()
	defer mutex.RUnlock()
	query := downloadQuery(search, folder)
	if exportableOnly {
		query = query.Where("comic_downloads.download_finished = 1 AND comic_downloads.deleting IS NOT 1")
	}
	index := &DownloadIndex{IDs: []string{}}
	if err := query.Pluck("comic_downloads.id", &index.IDs).Error; err != nil {
		return nil, err
	}
	var err error
	index.Items, err = downloadCards(index.IDs[:min(pageSize, len(index.IDs))])
	return index, err
}

func ListDownloadCards(ids []string) ([]DownloadCard, error) {
	if len(ids) > maxDownloadPageSize {
		return nil, errors.New("too many download IDs")
	}
	mutex.RLock()
	defer mutex.RUnlock()
	return downloadCards(ids)
}

func downloadCards(ids []string) ([]DownloadCard, error) {
	cards := []DownloadCard{}
	if len(ids) == 0 {
		return cards, nil
	}
	err := db.Model(&ComicDownload{}).Where("id IN ?", ids).Find(&cards).Error
	return cards, err
}
