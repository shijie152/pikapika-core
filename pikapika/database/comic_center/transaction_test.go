package comic_center

import (
	"errors"

	"gorm.io/gorm"
	"testing"
)

// ---------- 事务原子性 ----------

// CreateDownload: 章节创建失败时, 漫画必须整体回滚
func TestCreateDownloadAtomicity(t *testing.T) {
	newTestDB(t)
	// 预先占用一个 ep 主键
	mustDownload(t, "seed", 1)
	seedEps, _ := ListDownloadEpByComicId("seed")

	// 新漫画带一个重复 ep id -> 事务中 Create ep 失败
	comic := &ComicDownload{}
	comic.ID = "atomic-1"
	badEps := []ComicDownloadEp{
		{ComicId: "atomic-1", ID: seedEps[0].ID, EpOrder: 0}, // 主键冲突
	}
	err := CreateDownload(comic, &badEps)
	if err == nil {
		t.Fatal("expected error from duplicate ep id")
	}
	// 漫画必须回滚, 不能留下半状态
	if c, _ := FindComicDownloadById("atomic-1"); c != nil {
		t.Fatalf("comic should be rolled back, found %+v", c)
	}
}

// AddDownload: 漫画不存在的追加操作, 必须报错且不产生孤儿章节
func TestAddDownloadNoOrphan(t *testing.T) {
	newTestDB(t)
	add := &ComicDownload{}
	add.ID = "ghost"
	add.Title = "幽灵"
	extra := []ComicDownloadEp{
		{ComicId: "ghost", ID: "ghost-ep1", EpOrder: 0},
	}
	err := AddDownload(add, &extra)
	if err == nil {
		t.Fatal("AddDownload on missing comic should error")
	}
	// 漫画不存在时不应残留章节
	eps, _ := ListDownloadEpByComicId("ghost")
	if len(eps) != 0 {
		t.Fatalf("orphan eps created: %+v", eps)
	}
}

// FetchPictures: 章节不存在的图片写入, 必须报错且不产生孤儿图片
func TestFetchPicturesNoOrphan(t *testing.T) {
	newTestDB(t)
	pics := []ComicDownloadPicture{
		{ID: "orphan-pic", ComicId: "nope", EpId: "nope-ep", EpOrder: 0},
	}
	err := FetchPictures("nope", "nope-ep", &pics)
	if err == nil {
		t.Fatal("FetchPictures on missing ep should error")
	}
	// 章节不存在时, 图片不该残留
	var count int64
	db.Model(&ComicDownloadPicture{}).Count(&count)
	if count != 0 {
		t.Fatalf("orphan pictures created: %d", count)
	}
}

// EpSuccess: 漫画不存在时不得报错 (现状: 静默 0 行, 无副作用即可)
func TestEpSuccessOnMissingComic(t *testing.T) {
	newTestDB(t)
	// 没有漫画, 直接给 ep 完成
	err := EpSuccess("missing-comic", "missing-ep")
	if err != nil {
		t.Fatal(err)
	}
}

// PictureSuccess: 漫画不存在时不得报错
func TestPictureSuccessOnMissingComic(t *testing.T) {
	newTestDB(t)
	err := PictureSuccess("missing", "missing-ep", "missing-pic", 1, "png", 1, 1, "/x")
	if err != nil {
		t.Fatal(err)
	}
}

// ResetAll: 全部重置后失败标记清除, 计数不受影响
func TestResetAllAtomicity(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "r1", 2)
	DownloadFailed("r1")
	if err := ResetAll(); err != nil {
		t.Fatal(err)
	}
	c := mustLoad(t, "r1")
	if c.DownloadFailed {
		t.Fatal("failed flag should be cleared")
	}
	// 计数保留
	if c.SelectedEpCount != 2 {
		t.Fatalf("SelectedEpCount = %d", c.SelectedEpCount)
	}
}

// TrueDelete: 物理删除后三个表一致 (无残留)
func TestTrueDeleteConsistency(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "td1", 2)
	eps, _ := ListDownloadEpByComicId("td1")
	FetchPictures("td1", eps[0].ID, &[]ComicDownloadPicture{
		{ID: "td1-p1", ComicId: "td1", EpId: eps[0].ID, EpOrder: 0},
	})
	if err := TrueDelete("td1"); err != nil {
		t.Fatal(err)
	}
	// 三表全空
	var comicCount, epCount, picCount int64
	db.Model(&ComicDownload{}).Count(&comicCount)
	db.Model(&ComicDownloadEp{}).Count(&epCount)
	db.Model(&ComicDownloadPicture{}).Count(&picCount)
	if comicCount != 0 || epCount != 0 || picCount != 0 {
		t.Fatalf("残留: comics=%d eps=%d pics=%d", comicCount, epCount, picCount)
	}
}

// Transaction 包装: 失败时整体回滚
func TestTransactionWrapper(t *testing.T) {
	newTestDB(t)
	mustDownload(t, "tw1", 0)

	err := Transaction(func(tx *gorm.DB) error {
		tx.Model(&ComicDownload{}).Where("id = ?", "tw1").Update("title", "改1")
		return errors.New("boom")
	})
	if err == nil {
		t.Fatal("expected error")
	}
	c := mustLoad(t, "tw1")
	if c.Title != "漫画 tw1" {
		t.Fatalf("transaction not rolled back: %q", c.Title)
	}
}
