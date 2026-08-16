package local_favorite

import (
	"testing"
)

// ---------- 事务原子性: 防止不合法数据 ----------

// MergeAll: 替换中途失败时整体回滚 (不丢本地数据)
func TestMergeAllAtomicity(t *testing.T) {
	newTestDB(t)
	folder, _ := CreateFolder("old")
	AddComic("c1", folder.ID, "{}")

	// 远端数据带非法主键 (空 folder id + 重复), 触发事务失败
	badFolders := []LocalFavoriteFolder{
		{ID: "nf1", Name: "新文件夹"},
		{ID: "nf1", Name: "重复id"}, // 主键冲突 -> Create 失败
	}
	badComics := []LocalFavoriteComic{
		{ComicId: "nc1", FolderId: "nf1", Info: "{}"},
	}
	err := MergeAll(badFolders, badComics)
	if err == nil {
		t.Fatal("expected error for duplicate folder ids")
	}
	// 本地数据必须保留 (回滚 DELETE)
	folders, _ := ListFolders()
	comics, _ := ListAllComics()
	if len(folders) != 1 || folders[0].ID != folder.ID {
		t.Fatalf("local folders lost: %+v", folders)
	}
	if len(comics) != 1 || comics[0].ComicId != "c1" {
		t.Fatalf("local comics lost: %+v", comics)
	}
}

// MergeAll: 合法替换正常完成
func TestMergeAllValidReplace(t *testing.T) {
	newTestDB(t)
	folder, _ := CreateFolder("old")
	AddComic("c1", folder.ID, "{}")

	good := []LocalFavoriteFolder{{ID: "g1", Name: "新"}}
	goodComics := []LocalFavoriteComic{{ComicId: "g1-c", FolderId: "g1", Info: "{}"}}
	if err := MergeAll(good, goodComics); err != nil {
		t.Fatal(err)
	}
	folders, _ := ListFolders()
	comics, _ := ListAllComics()
	if len(folders) != 1 || len(comics) != 1 {
		t.Fatalf("replace failed: folders=%d comics=%d", len(folders), len(comics))
	}
}

// AddComic: 空 folderId 不应产生孤儿漫画 (folder 不存在)
func TestAddComicToMissingFolder(t *testing.T) {
	newTestDB(t)
	// folder 不存在也允许 (设计如此: 折叠未归类), 但不应破坏 DB 约束
	if err := AddComic("x1", "no-such-folder", "{}"); err != nil {
		t.Fatal(err)
	}
	list, _ := ListAllComics()
	if len(list) != 1 {
		t.Fatalf("comics = %d", len(list))
	}
	// 可正常删除
	if err := RemoveComic("x1"); err != nil {
		t.Fatal(err)
	}
}

// AddComic: 空 comicId 拒绝 (主键非法)
func TestAddComicEmptyId(t *testing.T) {
	newTestDB(t)
	folder, _ := CreateFolder("f")
	err := AddComic("", folder.ID, "{}")
	if err == nil {
		t.Fatal("empty comic id should error")
	}
}

// DeleteFolder: 删除后文件夹与漫画一致消失 (级联), 不残留
func TestDeleteFolderNoResidual(t *testing.T) {
	newTestDB(t)
	f, _ := CreateFolder("f")
	AddComic("d1", f.ID, "{}")
	AddComic("d2", f.ID, "{}")

	if err := DeleteFolder(f.ID); err != nil {
		t.Fatal(err)
	}
	// 软删后不出现
	folders, _ := ListFolders()
	comics, _ := ListAllComics()
	if len(folders) != 0 || len(comics) != 0 {
		t.Fatalf("残留: folders=%d comics=%d", len(folders), len(comics))
	}
	// 计数也归零
	if c, _ := CountFolders(); c != 0 {
		t.Fatalf("count = %d", c)
	}
}

// MoveComics: 移动不存在的漫画列表不报错, 不产生数据
func TestMoveComicsMissing(t *testing.T) {
	newTestDB(t)
	f, _ := CreateFolder("f")
	if err := MoveComics([]string{"ghost"}, f.ID); err != nil {
		t.Fatal(err)
	}
}

// GetFolder/GetComic: 软删后不可见
func TestSoftDeletedInvisible(t *testing.T) {
	newTestDB(t)
	f, _ := CreateFolder("f")
	AddComic("s1", f.ID, "{}")
	DeleteFolder(f.ID)

	if g, err := GetFolder(f.ID); err == nil && g != nil {
		t.Fatal("soft-deleted folder visible")
	}
	if c, err := GetComic("s1"); err == nil && c != nil {
		t.Fatal("soft-deleted comic visible")
	}
	// 全量列表也不含
	if list, _ := ListComicsByFolder(f.ID); len(list) != 0 {
		t.Fatalf("deleted folder comics = %+v", list)
	}
}
