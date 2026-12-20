package book

import (
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var uploadID = regexp.MustCompile(`^[A-Za-z0-9]{32}$`)

func (e *zoteroEditor) fileForm(api zoteroLocalAPI, key, match string, params url.Values, out any) error {
	if err := e.authorize(api); err != nil {
		return err
	}
	req, err := http.NewRequest("POST", zoteroLocalLibraryURL+"/items/"+key+"/file", strings.NewReader(params.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if match == "" {
		req.Header.Set("If-None-Match", "*")
	} else {
		req.Header.Set("If-Match", match)
	}
	client := *api.client
	client.Timeout = 2 * time.Minute
	return e.request(api, client, req, true, out)
}

func (e *zoteroEditor) uploadPDF(api zoteroLocalAPI, key string, f *os.File, info os.FileInfo, sum, match, filename string) error {
	var reply struct {
		UploadKey string
		Exists    int
	}
	err := e.fileForm(api, key, match, url.Values{
		"md5": {sum}, "filename": {filename},
		"filesize":    {strconv.FormatInt(info.Size(), 10)},
		"mtime":       {strconv.FormatInt(info.ModTime().UnixMilli(), 10)},
		"contentType": {"application/pdf"},
	}, &reply)
	if err != nil || reply.Exists == 1 {
		return err
	}
	// Do not forward the API key or trust a URL supplied by the receiver.
	if !uploadID.MatchString(reply.UploadKey) {
		return errUncertain
	}
	endpoint := strings.TrimSuffix(zoteroLocalLibraryURL, "/users/0") + "/local/uploads/" + reply.UploadKey
	req, err := http.NewRequest("POST", endpoint, io.NewSectionReader(f, 0, info.Size()))
	if err != nil {
		return err
	}
	req.ContentLength = info.Size()
	req.Header.Set("Content-Type", "application/octet-stream")
	client := *api.client
	client.Timeout = 10 * time.Minute
	if err = e.request(api, client, req, false, nil); err != nil {
		return err
	}
	return e.fileForm(api, key, match, url.Values{"upload": {reply.UploadKey}}, nil)
}

func (e *zoteroEditor) importAttachment(api zoteroLocalAPI, root, target, src string, info os.FileInfo) (item importedPDF, err error) {
	if info.Size() > 4<<30 || !zoteroPathSegment(info.Name()) {
		return item, errors.New("Zotero 不支持此文件名或文件超过 4 GB")
	}
	f, err := os.Open(src)
	if err != nil {
		return item, err
	}
	defer f.Close()
	// The local API requires this checksum before accepting the bytes.
	hash := md5.New()
	if n, err := io.Copy(hash, f); err != nil || n != info.Size() {
		return item, errors.New("无法完整读取 PDF")
	}
	collections := []string{}
	if target != "" {
		collections = append(collections, target)
	}
	if err = e.authorize(api); err != nil {
		return item, err
	}
	var reply attachmentCreateReply
	name := filepath.Base(src)
	data := newPDFAttachment(name, collections)
	if err = e.send(api, "/items", []any{data}, &reply); err != nil {
		return item, err
	}
	key, err := reply.createdKey()
	if err != nil {
		return item, err
	}
	if err = e.uploadPDF(api, key, f, info, fmt.Sprintf("%x", hash.Sum(nil)), "", name); err != nil {
		return item, fmt.Errorf("%w，请在 Zotero 核对附件 %s（%s）", err, name, key)
	}
	obj, err := api.object("items", key)
	if err != nil || obj.Data.ParentItem != nil && obj.Data.ParentItem != false || obj.Data.ItemType != "attachment" || obj.Data.LinkMode != "imported_file" || !slices.Equal(obj.Data.Collections, collections) {
		return item, errUncertain
	}
	path, err := api.attachmentPath(context.Background(), root, key, obj.Data.Filename, nil)
	if err != nil {
		return item, err
	}
	saved, err := os.Lstat(path)
	if err != nil || !saved.Mode().IsRegular() || saved.Size() != info.Size() {
		return item, errUncertain
	}
	return importedPDF{path: path, info: saved, key: key, version: *obj.Version}, nil
}

// Zotero v3 returns saved objects; older responses may only include keys.
type attachmentCreateReply struct {
	Successful map[string]struct{ Key string }
	Success    map[string]string
	Failed     map[string]struct {
		Code    int
		Message string
	}
}

func (r attachmentCreateReply) createdKey() (string, error) {
	if failure, ok := r.Failed["0"]; ok {
		msg := strings.Join(strings.Fields(failure.Message), " ")
		if msg == "" {
			msg = "请检查目标分类和写入权限"
		}
		return "", fmt.Errorf("Zotero 拒绝创建附件（%d）：%.240s", failure.Code, msg)
	}
	key := r.Successful["0"].Key
	legacy := r.Success["0"]
	if key == "" {
		key = legacy
	}
	if !zKey.MatchString(key) || (legacy != "" && legacy != key) {
		return "", errors.New("无法确认附件是否已创建，请先在 Zotero 中核对")
	}
	return key, nil
}

// Zotero processes filename as a path, so linkMode must precede it on the wire.
// A map would serialize filename first in alphabetical order.
type pdfAttachmentRequest struct {
	ItemType    string   `json:"itemType"`
	LinkMode    string   `json:"linkMode"`
	Filename    string   `json:"filename"`
	Title       string   `json:"title"`
	ContentType string   `json:"contentType"`
	Collections []string `json:"collections"`
}

func newPDFAttachment(name string, collections []string) pdfAttachmentRequest {
	return pdfAttachmentRequest{ItemType: "attachment", LinkMode: "imported_file", Filename: name, Title: strings.TrimSuffix(name, filepath.Ext(name)), ContentType: "application/pdf", Collections: collections}
}
