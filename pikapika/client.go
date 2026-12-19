// 透传Client的功能并增加缓存

package pikapika

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	source "github.com/niuhuan/pica-go"
	"golang.org/x/net/proxy"
	"net"
	"net/http"
	"net/url"
	"pikapika/pikapika/database/comic_center"
	"pikapika/pikapika/database/network_cache"
	"pikapika/pikapika/database/properties"
	"regexp"
	"sync"
	"time"
)

import (
	"context"
	"strconv"
	"strings"
)

func InitClient() {
	client.Timeout = time.Second * 60
	switchAddress, _ = properties.LoadIntProperty("switchAddress", 1)
	imageSwitchAddress, _ = properties.LoadIntProperty("imageSwitchAddress", 0)
	proxy, _ := properties.LoadProxy()
	changeProxyUrl(proxy)
}

var clientMu sync.RWMutex
var client = source.Client{}

// Keep a stable transport and token for all pages of one episode.
func downloadClient() source.Client {
	clientMu.RLock()
	defer clientMu.RUnlock()
	snapshot := client
	if snapshot.Timeout <= 0 || snapshot.Timeout > 10*time.Second {
		snapshot.Timeout = 10 * time.Second
	}
	return snapshot
}

var dialer = &net.Dialer{
	Timeout:   30 * time.Second,
	KeepAlive: 30 * time.Second,
}

// SwitchAddress
var switchAddresses = map[int]string{
	1: "172.67.194.19:443",
	2: "172.67.80.1:443",
	3: "104.21.235.3:443",
	4: "104.21.235.4:443",
	5: "104.21.91.145:443",
	6: "172.67.7.24:443",
	7: "104.20.180.50:443",
	8: "104.20.181.50:443",
	9: "104.22.64.159:443",
}

var switchAddress = 1

// switchAddressForDial 返回当前分流地址: 优先使用 reloadSwitchAddress 同步的列表, 否则静态表
func switchAddressForDial() string {
	clientMu.RLock()
	idx := switchAddress
	clientMu.RUnlock()
	raw, _ := properties.LoadProperty("switchAddresses", "")
	if raw != "" {
		var list []string
		if err := json.Unmarshal([]byte(raw), &list); err == nil {
			if idx > 0 && idx <= len(list) {
				return list[idx-1]
			}
		}
	}
	if sAddr, ok := switchAddresses[idx]; ok {
		return sAddr
	}
	return ""
}

var switchAddressPattern, _ = regexp.Compile("^.+picacomic\\.com:\\d+$")

func newAPITransport(dial func(context.Context, string, string) (net.Conn, error)) *http.Transport {
	return &http.Transport{
		TLSHandshakeTimeout:   time.Second * 10,
		ExpectContinueTimeout: time.Second * 10,
		ResponseHeaderTimeout: time.Second * 10,
		IdleConnTimeout:       time.Second * 10,
		DialContext:           dial,
	}
}

func closeIdleTransport(transport http.RoundTripper) {
	if transport, ok := transport.(*http.Transport); ok {
		transport.CloseIdleConnections()
	}
}

func changeProxyUrl(urlStr string) bool {
	clientMu.Lock()
	defer clientMu.Unlock()
	oldClientTransport := client.Transport
	oldImageTransport := imageHttpClient.Transport
	if urlStr == "" {
		client.Transport = newAPITransport(func(ctx context.Context, network, addr string) (net.Conn, error) {
			if sAddr := switchAddressForDial(); sAddr != "" {
				addr = sAddr
			}
			return dialer.DialContext(ctx, network, addr)
		})
		imageHttpClient.Transport = newImageTransport(func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		})
		closeIdleTransport(oldClientTransport)
		closeIdleTransport(oldImageTransport)
		return false
	}
	proxyUrl, err := url.Parse(urlStr)
	if err != nil {
		return false
	}
	proxyDialer, err := proxy.FromURL(proxyUrl, proxy.Direct)
	if err != nil {
		return false
	}
	client.Transport = newAPITransport(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if sAddr := switchAddressForDial(); sAddr != "" {
			addr = sAddr
		}
		return proxyDialer.Dial(network, addr)
	})
	imageHttpClient.Transport = newImageTransport(func(ctx context.Context, network, addr string) (net.Conn, error) {
		return proxyDialer.Dial(network, addr)
	})
	closeIdleTransport(oldClientTransport)
	closeIdleTransport(oldImageTransport)
	return true
}

func userProfile() (string, error) {
	return serialize(client.UserProfile())
}

func punchIn() (string, error) {
	return serialize(client.PunchIn())
}

func categories() (string, error) {
	return cacheable("CATEGORIES", time.Hour*3, func() (interface{}, error) {
		return client.Categories()
	})
}

func collections(_ string) (string, error) {
	return cacheable("COLLECTIONS", time.Hour*3, func() (interface{}, error) {
		return client.Collections()
	})
}

func comics(params string) (string, error) {
	var paramsStruct struct {
		Category    string `json:"category"`
		Tag         string `json:"tag"`
		Author      string `json:"author"`
		CreatorId   string `json:"creatorId"`
		ChineseTeam string `json:"chineseTeam"`
		Sort        string `json:"sort"`
		Page        int    `json:"page"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	return cacheable(
		fmt.Sprintf("COMICS$%s$%s$%s$%s$%s$%s$%d", paramsStruct.Category, paramsStruct.Tag, paramsStruct.Author, paramsStruct.CreatorId, paramsStruct.ChineseTeam, paramsStruct.Sort, paramsStruct.Page),
		time.Hour*2,
		func() (interface{}, error) {
			return client.Comics(paramsStruct.Category, paramsStruct.Tag, paramsStruct.Author, paramsStruct.CreatorId, paramsStruct.ChineseTeam, paramsStruct.Sort, paramsStruct.Page)
		},
	)
}

func searchComics(params string) (string, error) {
	var paramsStruct struct {
		Categories []string `json:"categories"`
		Keyword    string   `json:"keyword"`
		Sort       string   `json:"sort"`
		Page       int      `json:"page"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	categories := paramsStruct.Categories
	keyword := paramsStruct.Keyword
	sort := paramsStruct.Sort
	page := paramsStruct.Page
	//
	var categoriesInKey string
	if len(categories) == 0 {
		categoriesInKey = ""
	} else {
		b, _ := json.Marshal(categories)
		categoriesInKey = string(b)
	}
	return cacheable(
		fmt.Sprintf("SEARCH$%s$%s$%s$%d", categoriesInKey, keyword, sort, page),
		time.Hour*2,
		func() (interface{}, error) {
			return client.SearchComics(categories, keyword, sort, page)
		},
	)
}

func randomComics() (string, error) {
	return cacheable(
		fmt.Sprintf("RANDOM"),
		time.Millisecond*1,
		func() (interface{}, error) {
			return client.RandomComics()
		},
	)
}

func leaderboard(typeName string) (string, error) {
	return cacheable(
		fmt.Sprintf("LEADERBOARD$%s", typeName),
		time.Second*200,
		func() (interface{}, error) {
			return client.Leaderboard(typeName)
		},
	)
}

func comicInfo(comicId string) (string, error) {
	key := fmt.Sprintf("COMIC_INFO$%s", comicId)
	cache, err := cacheable(key, time.Hour*24*7, func() (interface{}, error) {
		return client.ComicInfo(comicId)
	})
	if err != nil {
		return "", err
	}
	var comic source.ComicInfo
	if err = json.Unmarshal([]byte(cache), &comic); err != nil {
		return "", err
	}
	// 标记历史记录
	view := comic_center.ComicView{}
	view.ID = comicId
	view.CreatedAt = comic.CreatedAt
	view.UpdatedAt = comic.UpdatedAt
	view.Title = comic.Title
	view.Author = comic.Author
	view.PagesCount = int32(comic.PagesCount)
	view.EpsCount = int32(comic.EpsCount)
	view.Finished = comic.Finished
	c, _ := json.Marshal(comic.Categories)
	view.Categories = string(c)
	view.ThumbOriginalName = comic.Thumb.OriginalName
	view.ThumbFileServer = comic.Thumb.FileServer
	view.ThumbPath = comic.Thumb.Path
	view.LikesCount = int32(comic.LikesCount)
	view.Description = comic.Description
	view.ChineseTeam = comic.ChineseTeam
	t, _ := json.Marshal(comic.Tags)
	view.Tags = string(t)
	view.AllowDownload = comic.AllowDownload
	view.ViewsCount = int32(comic.ViewsCount)
	view.IsFavourite = comic.IsFavourite
	view.IsLiked = comic.IsLiked
	view.CommentsCount = int32(comic.CommentsCount)
	err = comic_center.ViewComicUpdateInfo(&view)
	if err != nil {
		return "", err
	}
	// return
	return cache, nil
}

func ComicInfoCleanCache(comicId string) {
	key := fmt.Sprintf("COMIC_INFO$%s", comicId)
	network_cache.RemoveCache(key)
}

func epPage(params string) (string, error) {
	var paramsStruct struct {
		ComicId string `json:"comicId"`
		Page    int    `json:"page"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	comicId := paramsStruct.ComicId
	page := paramsStruct.Page
	//
	return cacheable(
		fmt.Sprintf("COMIC_EP_PAGE$%s$%d", comicId, page),
		time.Hour*2,
		func() (interface{}, error) {
			return client.ComicEpPage(comicId, page)
		},
	)
}

func comicPicturePageWithQuality(params string) (string, error) {
	var paramsStruct struct {
		ComicId string `json:"comicId"`
		EpOrder int    `json:"epOrder"`
		Page    int    `json:"page"`
		Quality string `json:"quality"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	comicId := paramsStruct.ComicId
	epOrder := paramsStruct.EpOrder
	page := paramsStruct.Page
	quality := paramsStruct.Quality
	//
	return cacheable(
		fmt.Sprintf("COMIC_EP_PAGE$%s$%ds$%ds$%s", comicId, epOrder, page, quality),
		time.Hour*2,
		func() (interface{}, error) {
			return client.ComicPicturePageWithQuality(comicId, epOrder, page, quality)
		},
	)
}

func switchLike(comicId string) (string, error) {
	point, err := client.SwitchLike(comicId)
	if err != nil {
		return "", err
	}
	// 更新viewLog里面的favour
	comic_center.ViewComicUpdateLike(comicId, strings.HasPrefix(*point, "un"))
	// 删除缓存
	ComicInfoCleanCache(comicId)
	return *point, nil
}

func switchFavourite(comicId string) (string, error) {
	point, err := client.SwitchFavourite(comicId)
	if err != nil {
		return "", err
	}
	// 更新viewLog里面的favour
	comic_center.ViewComicUpdateFavourite(comicId, strings.HasPrefix(*point, "un"))
	// 删除缓存
	ComicInfoCleanCache(comicId)
	return *point, nil
}

func favouriteComics(params string) (string, error) {
	var paramsStruct struct {
		Sort string `json:"sort"`
		Page int    `json:"page"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	sort := paramsStruct.Sort
	page := paramsStruct.Page
	//
	point, err := client.FavouriteComics(sort, page)
	if err != nil {
		return "", err
	}
	str, err := json.Marshal(point)
	if err != nil {
		return "", err
	}
	return string(str), nil
}

func recommendation(comicId string) (string, error) {
	return cacheable(
		fmt.Sprintf("RECOMMENDATION$%s", comicId),
		time.Hour*2,
		func() (interface{}, error) {
			return client.ComicRecommendation(comicId)
		},
	)
}

func comments(params string) (string, error) {
	var paramsStruct struct {
		ComicId string `json:"comicId"`
		Page    int    `json:"page"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	comicId := paramsStruct.ComicId
	page := paramsStruct.Page
	return cacheable(
		fmt.Sprintf("COMMENTS$%s$%d", comicId, page),
		time.Hour*2,
		func() (interface{}, error) {
			return client.ComicCommentsPage(comicId, page)
		},
	)
}

func commentChildren(params string) (string, error) {
	var paramsStruct struct {
		CommentId string `json:"commentId"`
		Page      int    `json:"page"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	commentId := paramsStruct.CommentId
	page := paramsStruct.Page
	return cacheable(
		fmt.Sprintf("COMMENT_CHILDREN$%s$%d", commentId, page),
		time.Hour*2,
		func() (interface{}, error) {
			return client.CommentChildren(commentId, page)
		},
	)
}

func postComment(params string) (string, error) {
	var paramsStruct struct {
		ComicId string `json:"comicId"`
		Content string `json:"content"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	err := client.PostComment(paramsStruct.ComicId, paramsStruct.Content)
	if err != nil {
		return "", err
	}
	network_cache.RemoveCaches("MY_COMMENTS$%")
	network_cache.RemoveCaches(fmt.Sprintf("COMMENTS$%s$%%", paramsStruct.ComicId))
	return "", nil
}

func postChildComment(params string) (string, error) {
	var paramsStruct struct {
		ComicId   string `json:"comicId"`
		CommentId string `json:"commentId"`
		Content   string `json:"content"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	err := client.PostChildComment(paramsStruct.CommentId, paramsStruct.Content)
	if err != nil {
		return "", err
	}
	network_cache.RemoveCaches(fmt.Sprintf("COMMENT_CHILDREN$%s$%%", paramsStruct.CommentId))
	network_cache.RemoveCaches("MY_COMMENTS$%")
	network_cache.RemoveCaches(fmt.Sprintf("COMMENTS$%s$%%", paramsStruct.ComicId))
	return "", nil
}

func postGameChildComment(params string) (string, error) {
	var paramsStruct struct {
		GameId    string `json:"gameId"`
		CommentId string `json:"commentId"`
		Content   string `json:"content"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	err := client.PostChildComment(paramsStruct.CommentId, paramsStruct.Content)
	if err != nil {
		return "", err
	}
	network_cache.RemoveCaches(fmt.Sprintf("GAME_COMMENT_CHILDREN$%s$%%", paramsStruct.CommentId))
	network_cache.RemoveCaches("MY_COMMENTS$%")
	network_cache.RemoveCaches(fmt.Sprintf("GAME_COMMENTS$%s$%%", paramsStruct.GameId))
	return "", nil
}

func switchLikeComment(params string) (string, error) {
	var paramsStruct struct {
		CommentId string `json:"commentId"`
		ComicId   string `json:"comicId"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	rsp, err := client.SwitchLikeComment(paramsStruct.CommentId)
	if err != nil {
		return "", err
	}
	network_cache.RemoveCaches(fmt.Sprintf("COMMENT_CHILDREN$%s$%%", paramsStruct.CommentId))
	network_cache.RemoveCaches("MY_COMMENTS$%")
	network_cache.RemoveCaches(fmt.Sprintf("COMMENTS$%s$%%", paramsStruct.ComicId))
	return *rsp, nil
}

func myComments(pageStr string) (string, error) {
	page, err := strconv.Atoi(pageStr)
	if err != nil {
		return "", err
	}
	return cacheable(
		fmt.Sprintf("MY_COMMENTS$%d", page),
		time.Hour*2,
		func() (interface{}, error) {
			return client.MyComments(page)
		},
	)
}

func games(pageStr string) (string, error) {
	page, err := strconv.Atoi(pageStr)
	if err != nil {
		return "", err
	}
	return cacheable(
		fmt.Sprintf("GAMES$%d", page),
		time.Hour*2,
		func() (interface{}, error) {
			return client.GamePage(page)
		},
	)
}

func game(gameId string) (string, error) {
	return cacheable(
		fmt.Sprintf("GAME$%s", gameId),
		time.Hour*2,
		func() (interface{}, error) {
			return client.GameInfo(gameId)
		},
	)
}

func gameComments(params string) (string, error) {
	var paramsStruct struct {
		GameId string `json:"gameId"`
		Page   int    `json:"page"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	gameId := paramsStruct.GameId
	page := paramsStruct.Page
	return cacheable(
		fmt.Sprintf("GAME_COMMENTS$%s$%d", gameId, page),
		time.Hour*2,
		func() (interface{}, error) {
			return client.GameCommentsPage(gameId, page)
		},
	)
}

func postGameComment(params string) (string, error) {
	var paramsStruct struct {
		GameId  string `json:"gameId"`
		Content string `json:"content"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	err := client.PostGameComment(paramsStruct.GameId, paramsStruct.Content)
	if err != nil {
		return "", err
	}
	network_cache.RemoveCaches("MY_COMMENTS$%")
	network_cache.RemoveCaches(fmt.Sprintf("GAME_COMMENTS$%s$%%", paramsStruct.GameId))
	return "", nil
}

func gameCommentChildren(params string) (string, error) {
	var paramsStruct struct {
		CommentId string `json:"commentId"`
		Page      int    `json:"page"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	commentId := paramsStruct.CommentId
	page := paramsStruct.Page
	return cacheable(
		fmt.Sprintf("GAME_COMMENT_CHILDREN$%s$%d", commentId, page),
		time.Hour*2,
		func() (interface{}, error) {
			return client.GameCommentChildren(commentId, page)
		},
	)
}

func switchLikeGameComment(params string) (string, error) {
	var paramsStruct struct {
		CommentId string `json:"commentId"`
		GameId    string `json:"gameId"`
	}
	json.Unmarshal([]byte(params), &paramsStruct)
	rsp, err := client.SwitchLikeComment(paramsStruct.CommentId)
	if err != nil {
		return "", err
	}
	network_cache.RemoveCaches(fmt.Sprintf("GAME_COMMENT_CHILDREN$%s$%%", paramsStruct.CommentId))
	network_cache.RemoveCaches("MY_COMMENTS$%")
	network_cache.RemoveCaches(fmt.Sprintf("GAME_COMMENTS$%s$%%", paramsStruct.GameId))
	return *rsp, nil
}

func updatePassword(params string) (string, error) {
	var paramsStruct struct {
		OldPassword string `json:"oldPassword"`
		NewPassword string `json:"newPassword"`
	}
	err := json.Unmarshal([]byte(params), &paramsStruct)
	if err != nil {
		return "", err
	}
	err = client.UpdatePassword(paramsStruct.OldPassword, paramsStruct.NewPassword)
	if err != nil {
		return "", err
	}
	setPassword(paramsStruct.NewPassword)
	return "", nil
}

func updateSlogan(slogan string) (string, error) {
	return "", client.UpdateSlogan(slogan)
}

func updateAvatar(avatarBase64 string) (string, error) {
	buff, err := base64.StdEncoding.DecodeString(avatarBase64)
	if err != nil {
		return "", err
	}
	return "", client.UpdateAvatar(buff)
}
