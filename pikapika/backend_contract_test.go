package pikapika

// 这些测试从 Flutter 使用的 FlatInvoke 入口验证后端契约。
// Pica API、图片服务器和本地数据库都在测试进程内替身化，测试不会访问外网。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pikapika/pikapika/database/comic_center"
	"pikapika/pikapika/database/local_favorite"
	"pikapika/pikapika/database/network_cache"
	"pikapika/pikapika/database/properties"
)

const contractComic = `{
  "_id":"c1","title":"测试漫画","author":"测试作者","pagesCount":2,
  "epsCount":1,"finished":true,"categories":["测试"],
  "thumb":{"originalName":"cover.png","fileServer":"","path":"cover.png"},
  "likesCount":3,"description":"描述","chineseTeam":"团队","tags":["标签"],
  "allowDownload":true,"viewsCount":4,"isFavourite":false,"isLiked":false,
  "commentsCount":1,"created_at":"2024-01-01T00:00:00Z","updated_at":"2024-01-02T00:00:00Z"
}`

const contractSimpleComic = `{
  "_id":"c1","title":"测试漫画","author":"测试作者","pagesCount":2,
  "epsCount":1,"finished":true,"categories":["测试"],
  "thumb":{"originalName":"cover.png","fileServer":"","path":"cover.png"},"likesCount":3
}`

func contractPicaResponse(data string) string {
	return fmt.Sprintf(`{"code":200,"data":%s}`, data)
}

func contractPNG() []byte {
	var buff bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.White)
	if err := png.Encode(&buff, img); err != nil {
		panic(err)
	}
	return buff.Bytes()
}

func contractPage(item string) string {
	return fmt.Sprintf(`{"total":1,"limit":20,"page":1,"pages":1,"docs":[%s]}`, item)
}

func contractServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		w.Header().Set("Content-Type", "application/json")

		switch {
		case path == "/auth/sign-in":
			fmt.Fprint(w, contractPicaResponse(`{"token":"contract-token"}`))
		case path == "/auth/register":
			fmt.Fprint(w, contractPicaResponse(`{}`))
		case path == "/users/profile":
			fmt.Fprint(w, contractPicaResponse(`{"user":{"_id":"u1","name":"测试用户","email":"u@example.com","isPunched":false}}`))
		case path == "/users/punch-in":
			fmt.Fprint(w, contractPicaResponse(`{"res":{"status":"ok","punchInLastDay":"2024-01-01"}}`))
		case path == "/categories":
			fmt.Fprint(w, contractPicaResponse(`{"categories":[{"_id":"cat1","title":"测试分类","description":"分类","isWeb":false,"active":true}]}`))
		case path == "/collections":
			fmt.Fprint(w, contractPicaResponse(`{"collections":[{"title":"测试合集","comics":[]}]}`))
		case path == "/comics" || strings.HasPrefix(path, "/comics?"):
			fmt.Fprint(w, contractPicaResponse(fmt.Sprintf(`{"comics":%s}`, contractPage(contractSimpleComic))))
		case path == "/comics/advanced-search":
			fmt.Fprint(w, contractPicaResponse(fmt.Sprintf(`{"comics":%s}`, contractPage(contractSimpleComic))))
		case path == "/comics/random" || path == "/comics/leaderboard":
			fmt.Fprint(w, contractPicaResponse(fmt.Sprintf(`{"comics":[%s]}`, contractSimpleComic)))
		case path == "/comics/knight-leaderboard":
			fmt.Fprint(w, contractPicaResponse(`{"users":[]}`))
		case path == "/comics/c1":
			fmt.Fprint(w, contractPicaResponse(fmt.Sprintf(`{"comic":%s}`, contractComic)))
		case path == "/comics/c1/eps":
			fmt.Fprint(w, contractPicaResponse(`{"eps":{"total":1,"limit":100,"page":1,"pages":1,"docs":[{"_id":"ep1","title":"第一话","order":1,"updated_at":"2024-01-01T00:00:00Z"}]}}`))
		case strings.HasPrefix(path, "/comics/c1/order/1/pages"):
			fmt.Fprint(w, contractPicaResponse(`{"pages":{"total":1,"limit":20,"page":1,"pages":1,"docs":[{"_id":"pic1","media":{"originalName":"p.png","fileServer":"","path":"p.png"}}]},"ep":{"_id":"ep1","title":"第一话","order":1}}`))
		case strings.HasSuffix(path, "/like") || strings.HasSuffix(path, "/favourite"):
			fmt.Fprint(w, contractPicaResponse(`{"action":"like"}`))
		case path == "/users/favourite":
			fmt.Fprint(w, contractPicaResponse(fmt.Sprintf(`{"comics":%s}`, contractPage(contractSimpleComic))))
		case path == "/comics/c1/recommendation":
			fmt.Fprint(w, contractPicaResponse(fmt.Sprintf(`{"comics":[%s]}`, contractSimpleComic)))
		case strings.HasSuffix(path, "/comments"):
			fmt.Fprint(w, contractPicaResponse(`{"comments":{"total":0,"limit":20,"page":1,"pages":1,"docs":[]},"topComments":[]}`))
		case strings.HasSuffix(path, "/childrens"):
			fmt.Fprint(w, contractPicaResponse(`{"comments":{"total":0,"limit":20,"page":1,"pages":1,"docs":[]}}`))
		case path == "/users/my-comments":
			fmt.Fprint(w, contractPicaResponse(`{"comments":{"total":0,"limit":20,"page":1,"pages":1,"docs":[]}}`))
		case path == "/games":
			fmt.Fprint(w, contractPicaResponse(`{"games":{"total":0,"limit":20,"page":1,"pages":1,"docs":[]}}`))
		case path == "/games/g1":
			fmt.Fprint(w, contractPicaResponse(`{"game":{"_id":"g1","title":"测试游戏","version":"1.0"}}`))
		case strings.HasPrefix(path, "/games/") && strings.HasSuffix(path, "/comments"):
			fmt.Fprint(w, contractPicaResponse(`{"comments":{"total":0,"limit":20,"page":1,"pages":1,"docs":[]},"topComments":[]}`))
		case strings.HasPrefix(path, "/comments/") && strings.HasSuffix(path, "/like"):
			fmt.Fprint(w, contractPicaResponse(`{"action":"like"}`))
		case strings.HasPrefix(path, "/comments/"):
			fmt.Fprint(w, contractPicaResponse(`{"comments":{"total":0,"limit":20,"page":1,"pages":1,"docs":[]}}`))
		case path == "/static/cover.png" || path == "/static/p.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write(contractPNG())
		default:
			// All write-only Pica operations return a successful empty response.
			fmt.Fprint(w, contractPicaResponse(`{}`))
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func setupBackendContract(t *testing.T) {
	t.Helper()
	oldSwitchAddress := switchAddress
	dir := t.TempDir()
	comic_center.InitDBConnect(dir)
	local_favorite.InitDBConnect(dir)
	network_cache.InitDBConnect(dir)
	properties.InitDBConnect(dir)
	remoteDir, downloadDir, tmpDir, homeDir = dir, dir, dir, dir
	client.Token = "contract-token"
	oldClientTransport := client.Client.Transport
	oldImageClient := imageHttpClient
	oldImageSwitchAddress := imageSwitchAddress
	imageSwitchAddress = -1

	server := contractServer(t)
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &picaMockTransport{target: u, server: server}
	client.Client.Transport = transport
	imageHttpClient = &http.Client{Transport: transport}
	t.Cleanup(func() {
		switchAddress = oldSwitchAddress
		client.Client.Transport = oldClientTransport
		imageHttpClient = oldImageClient
		imageSwitchAddress = oldImageSwitchAddress
	})
}

func TestBackendRemoteContractThroughFlatInvoke(t *testing.T) {
	setupBackendContract(t)

	localCalls := []struct {
		name   string
		params string
	}{
		{"saveProperty", `{"name":"contract-key","value":"value"}`},
		{"setUsername", "user@example.com"},
		{"setPassword", "old-password"},
		{"setSwitchAddress", "2"},
		{"setImageSwitchAddress", "3"},
		{"setDownloadRunning", "false"},
		{"saveDownloadAndExportPath", t.TempDir()},
		{"saveDownloadThreadCount", "4"},
		{"saveDownloadComicCount", "2"},
		{"saveDownloadCachePath", t.TempDir()},
	}
	for _, call := range localCalls {
		if _, err := FlatInvoke(call.name, call.params); err != nil {
			t.Fatalf("%s: %v", call.name, err)
		}
	}

	remoteCalls := []struct {
		name   string
		params string
	}{
		{"login", ""},
		{"preLogin", ""},
		{"register", `{}`},
		{"userProfile", ""},
		{"punchIn", ""},
		{"categories", ""},
		{"collections", ""},
		{"comics", `{"category":"测试","tag":"","author":"","creatorId":"","chineseTeam":"","sort":"ua","page":1}`},
		{"searchComics", `{"categories":["测试"],"keyword":"关键字","sort":"ua","page":1}`},
		{"randomComics", ""},
		{"leaderboard", "dd"},
		{"leaderboardOfKnight", ""},
		{"comicInfo", "c1"},
		{"comicEpPage", `{"comicId":"c1","page":1}`},
		{"comicPicturePageWithQuality", `{"comicId":"c1","epOrder":1,"page":1,"quality":"original"}`},
		{"switchLike", "c1"},
		{"switchFavourite", "c1"},
		{"favouriteComics", `{"sort":"dd","page":1}`},
		{"recommendation", "c1"},
		{"comments", `{"comicId":"c1","page":1}`},
		{"commentChildren", `{"commentId":"comment1","page":1}`},
		{"myComments", "1"},
		{"postComment", `{"comicId":"c1","content":"评论"}`},
		{"postChildComment", `{"comicId":"c1","commentId":"comment1","content":"回复"}`},
		{"game", "g1"},
		{"games", "1"},
		{"gameComments", `{"gameId":"g1","page":1}`},
		{"postGameComment", `{"gameId":"g1","content":"游戏评论"}`},
		{"gameCommentChildren", `{"commentId":"comment1","page":1}`},
		{"switchLikeComment", `{"commentId":"comment1","comicId":"c1"}`},
		{"postGameChildComment", `{"gameId":"g1","commentId":"comment1","content":"游戏回复"}`},
		{"updatePassword", `{"oldPassword":"old-password","newPassword":"new-password"}`},
		{"updateSlogan", "新签名"},
		{"updateAvatar", "aGVsbG8="},
	}
	for _, call := range remoteCalls {
		if _, err := FlatInvoke(call.name, call.params); err != nil {
			t.Fatalf("%s: %v", call.name, err)
		}
	}

	if got, _ := FlatInvoke("loadProperty", `{"name":"contract-key","defaultValue":"missing"}`); got != "value" {
		t.Fatalf("loadProperty = %q", got)
	}
	if got, _ := FlatInvoke("getUsername", ""); got != "user@example.com" {
		t.Fatalf("getUsername = %q", got)
	}
	if got, _ := FlatInvoke("getSwitchAddress", ""); got != "2" {
		t.Fatalf("getSwitchAddress = %q", got)
	}
	if got, _ := FlatInvoke("getImageSwitchAddress", ""); got != "3" {
		t.Fatalf("getImageSwitchAddress = %q", got)
	}
	if got, _ := FlatInvoke("downloadRunning", ""); got != "false" {
		t.Fatalf("downloadRunning = %q", got)
	}

	folderRaw, err := FlatInvoke("createLocalFavoriteFolder", "测试文件夹")
	if err != nil {
		t.Fatal(err)
	}
	var folder struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(folderRaw), &folder); err != nil || folder.ID == "" {
		t.Fatalf("folder = %q, err=%v", folderRaw, err)
	}
	comicParams := fmt.Sprintf(`{"comicId":"c1","folderId":"%s","info":"{}"}`, folder.ID)
	if _, err := FlatInvoke("addLocalFavoriteComic", comicParams); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("listLocalFavoriteComics", fmt.Sprintf(`{"folderId":"%s"}`, folder.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("listAllLocalFavoriteComics", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("getLocalFavoriteFolder", folder.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("countLocalFavoriteFolders", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("allCustomFolders", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("removeLocalFavoriteComic", "c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("deleteLocalFavoriteFolder", folder.ID); err != nil {
		t.Fatal(err)
	}
}

func TestBackendDownloadImageAndViewContract(t *testing.T) {
	setupBackendContract(t)

	comic := `{"id":"c1","title":"下载漫画","author":"作者","thumbOriginalName":"cover.png","thumbFileServer":"","thumbPath":"cover.png"}`
	ep := `{"id":"ep1","comicId":"c1","epOrder":1,"title":"第一话"}`
	if _, err := FlatInvoke("createDownload", fmt.Sprintf(`{"comic":%s,"epList":[%s]}`, comic, ep)); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("loadDownloadComic", "c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("allDownloads", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("downloadEpList", "c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("remoteImageData", `{"fileServer":"","path":"cover.png"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("remoteImagePreload", `{"fileServer":"","path":"p.png"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("downloadImagePath", "c1/logo"); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("viewComic", "c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("viewLogPage", `{"offset":0,"limit":20}`); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("loadView", "c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("storeViewEp", `{"comicId":"c1","epOrder":1,"epTitle":"第一话","pictureRank":1}`); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("loadViewedList", `["c1","missing"]`); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("loadViews", `["c1","missing"]`); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("getLocalFavoriteComics", `["c1","missing"]`); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("deleteDownloadComic", "c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := FlatInvoke("resetAllDownloads", ""); err != nil {
		t.Fatal(err)
	}
}

func TestBackendInvalidInputContract(t *testing.T) {
	setupBackendContract(t)
	invalid := []struct {
		method string
		params string
	}{
		{"setSwitchAddress", "not-a-number"},
		{"setImageSwitchAddress", "not-a-number"},
		{"setDownloadRunning", "not-a-bool"},
		{"saveDownloadThreadCount", "not-a-number"},
		{"saveDownloadComicCount", "not-a-number"},
		{"autoClean", "not-a-number"},
		{"myComments", "not-a-number"},
		{"games", "not-a-number"},
		{"updatePassword", "{"},
		{"updateAvatar", "not-base64"},
		{"listLocalFavoriteComics", "{"},
		{"moveLocalFavoriteComics", "{"},
		{"method-does-not-exist", ""},
	}
	for _, call := range invalid {
		if _, err := FlatInvoke(call.method, call.params); err == nil {
			t.Errorf("%s should reject %q", call.method, call.params)
		}
	}
}

func TestBackendLocalHistoryRoundTripContract(t *testing.T) {
	setupBackendContract(t)
	if err := comic_center.ViewComicUpdateInfo(&comic_center.ComicView{
		ComicInfo: comic_center.ComicInfo{
			ComicSimple: comic_center.ComicSimple{ID: "history1", Title: "历史漫画"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	historyPath := filepath.Join(dir, "pk.histories")
	if err := exportHistoriesToFile(historyPath); err != nil {
		t.Fatal(err)
	}
	comic_center.ClearAllViewLog()
	if err := mergeHistoriesFromLocal(dir); err != nil {
		t.Fatal(err)
	}
	if got, err := comic_center.LoadViewLog("history1"); err != nil || got == nil || got.Title != "历史漫画" {
		t.Fatalf("restored history = %+v, err=%v", got, err)
	}

	if err := os.WriteFile(filepath.Join(dir, "bad"), []byte("not-json"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := mergeHistoriesFromFile(filepath.Join(dir, "bad")); err == nil {
		t.Fatal("invalid history JSON should fail")
	}
}
