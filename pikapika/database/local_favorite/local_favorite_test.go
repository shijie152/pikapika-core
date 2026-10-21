package local_favorite

import (
	"os"
	"testing"
)

func newTestDB(t *testing.T) {
	dir, err := os.MkdirTemp("", "local-favorite-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	InitDBConnect(dir)
}

func TestFolderLifecycle(t *testing.T) {
	newTestDB(t)

	// 创建文件夹
	folder, err := CreateFolder("我的收藏")
	if err != nil {
		t.Fatal(err)
	}
	if folder.ID == "" || folder.Name != "我的收藏" {
		t.Fatalf("folder = %+v", folder)
	}
	names, err := AllCustomFolders()
	if err != nil || len(names) != 1 || names[0] != "我的收藏" {
		t.Fatalf("AllCustomFolders = %v, %v", names, err)
	}

	// 更新
	folder.Name = "改名"
	if err := UpdateFolder(folder); err != nil {
		t.Fatal(err)
	}
	got, err := GetFolder(folder.ID)
	if err != nil || got.Name != "改名" {
		t.Fatalf("after update = %+v, %v", got, err)
	}

	// 删除后不可见
	if err := DeleteFolder(folder.ID); err != nil {
		t.Fatal(err)
	}
	count, _ := CountFolders()
	if count != 0 {
		t.Fatalf("CountFolders = %d, want 0", count)
	}
	if f, err := GetFolder(folder.ID); err == nil && f != nil {
		t.Fatal("deleted folder should not be visible")
	}
}

func TestComicUpsert(t *testing.T) {
	newTestDB(t)
	folder, _ := CreateFolder("f1")

	// 添加
	if err := AddComic("comic-1", folder.ID, `{"id":"comic-1"}`); err != nil {
		t.Fatal(err)
	}
	// 重复添加同 id 应 upsert 不报错
	if err := AddComic("comic-1", folder.ID, `{"id":"comic-1","title":"x"}`); err != nil {
		t.Fatal(err)
	}
	list, err := ListAllComics()
	if err != nil || len(list) != 1 {
		t.Fatalf("ListAllComics = %+v, %v", list, err)
	}
	if list[0].Info != `{"id":"comic-1","title":"x"}` {
		t.Fatalf("upsert info = %s", list[0].Info)
	}

	// 移除 (软删)
	if err := RemoveComic("comic-1"); err != nil {
		t.Fatal(err)
	}
	list, _ = ListAllComics()
	if len(list) != 0 {
		t.Fatalf("after remove, ListAllComics = %+v", list)
	}
	// 软删后重新添加应复活
	if err := AddComic("comic-1", folder.ID, "{}"); err != nil {
		t.Fatal(err)
	}
	list, _ = ListAllComics()
	if len(list) != 1 {
		t.Fatalf("after re-add, ListAllComics = %+v", list)
	}
}

func TestMoveComics(t *testing.T) {
	newTestDB(t)
	f1, _ := CreateFolder("f1")
	f2, _ := CreateFolder("f2")
	AddComic("a", f1.ID, "{}")
	AddComic("b", f1.ID, "{}")

	if err := MoveComics([]string{"a"}, f2.ID); err != nil {
		t.Fatal(err)
	}
	in1, _ := ListComicsByFolder(f1.ID)
	in2, _ := ListComicsByFolder(f2.ID)
	if len(in1) != 1 || in1[0].ComicId != "b" {
		t.Fatalf("folder1 = %+v", in1)
	}
	if len(in2) != 1 || in2[0].ComicId != "a" {
		t.Fatalf("folder2 = %+v", in2)
	}
}

func TestGetComics(t *testing.T) {
	newTestDB(t)
	f, _ := CreateFolder("f")
	AddComic("a", f.ID, "{}")
	AddComic("b", f.ID, "{}")
	AddComic("deleted", f.ID, "{}")
	RemoveComic("deleted")

	comics, err := GetComics([]string{"a", "b", "deleted", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	if len(comics) != 2 {
		t.Fatalf("GetComics = %+v", comics)
	}
}

func TestMergeAll(t *testing.T) {
	newTestDB(t)
	f1, _ := CreateFolder("old")
	AddComic("c1", f1.ID, "{}")

	// 远端数据整体替换
	remoteFolders := []LocalFavoriteFolder{{ID: "nf", Name: "new"}}
	remoteComics := []LocalFavoriteComic{{ComicId: "nc", FolderId: "nf", Info: "{}"}}
	if err := MergeAll(remoteFolders, remoteComics); err != nil {
		t.Fatal(err)
	}
	folders, _ := ListFolders()
	comics, _ := ListAllComics()
	if len(folders) != 1 || folders[0].ID != "nf" {
		t.Fatalf("folders = %+v", folders)
	}
	if len(comics) != 1 || comics[0].ComicId != "nc" {
		t.Fatalf("comics = %+v", comics)
	}
}

func TestDeleteFolderCascadesComics(t *testing.T) {
	newTestDB(t)
	f, _ := CreateFolder("f")
	AddComic("x", f.ID, "{}")

	if err := DeleteFolder(f.ID); err != nil {
		t.Fatal(err)
	}
	list, _ := ListAllComics()
	if len(list) != 0 {
		t.Fatalf("cascade delete failed: %+v", list)
	}
}
