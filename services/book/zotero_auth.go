package book

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var errZoteroChanged = errors.New("Zotero 书库或内容已变化，请刷新后重试")
var errUncertain = errors.New("无法确认 Zotero 操作结果，请先核对书库")

// Only read the stable instance ID. An exclusive lock can prevent normal reads.
func zoteroIdentity(root string) string {
	path := filepath.ToSlash(filepath.Join(root, "zotero.sqlite"))
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return ""
	}
	defer db.Close()
	var id string
	if db.QueryRow(`SELECT value FROM settings WHERE setting='localAPI' AND key='serverID'`).Scan(&id) != nil || len(id) != 12 {
		return ""
	}
	return id
}

type zoteroEditor struct {
	sync.Mutex
	server, token string
	remember      bool
	lastVersion   int64
	undo          []zPatch
	ticket        string
}

func (e *zoteroEditor) send(api zoteroLocalAPI, path string, body any, out any) error {
	auth := path == "/local/authorize"
	endpoint := zoteroLocalLibraryURL + path
	method := "PATCH"
	client := *api.client
	if auth {
		endpoint = strings.TrimSuffix(zoteroLocalLibraryURL, "/users/0") + path
		client.Timeout = 90 * time.Second
		method = "POST"
	} else if path == "/collections" || path == "/items" {
		method = "POST"
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, endpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return e.request(api, client, req, !auth, out)
}
func (e *zoteroEditor) request(api zoteroLocalAPI, client http.Client, req *http.Request, authenticated bool, out any) error {
	req.Header.Set("Zotero-Server-ID", api.server)
	req.Header.Set("Zotero-API-Version", "3")
	if authenticated {
		req.Header.Set("Zotero-API-Key", e.token)
		if !e.remember {
			e.token = ""
		}
	}
	res, err := client.Do(req)
	if err != nil {
		return errUncertain
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401, 403:
		e.token = ""
		return errors.New("未获得 Zotero 编辑授权，书库仍可阅读")
	case 412, 428:
		return errZoteroChanged
	case 429:
		if seconds, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && seconds > 0 {
			return fmt.Errorf("Zotero 授权次数已达上限，请在 %d 秒后重试", seconds)
		}
		return errors.New("授权请求过于频繁，请稍后再试")
	case 200, 201, 204:
	default:
		if res.StatusCode >= 500 {
			return errUncertain
		}
		return fmt.Errorf("Zotero 拒绝了操作（%d）", res.StatusCode)
	}
	if res.Header.Get("Zotero-Server-ID") != api.server {
		return errUncertain
	}
	e.lastVersion, _ = strconv.ParseInt(res.Header.Get("Last-Modified-Version"), 10, 64)
	if out != nil && json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out) != nil {
		return errUncertain
	}
	return nil
}
func (e *zoteroEditor) authorize(api zoteroLocalAPI) error {
	if e.token != "" {
		return nil
	}
	var reply struct {
		Key      string
		Remember bool
	}
	if err := e.send(api, "/local/authorize", map[string]string{"appName": "H-Reader"}, &reply); err != nil {
		return err
	}
	if reply.Key == "" {
		return errors.New("Zotero 授权失败")
	}
	e.token = reply.Key
	e.remember = reply.Remember
	return nil
}
