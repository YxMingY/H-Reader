package book

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// An instance ID identifies a database, not a Zotero account. Only send a
// connection-specific proof of the account, never the username or numeric ID.
func AccountProof(root string, secret []byte) string {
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
	var id int64
	if db.QueryRow("SELECT value FROM settings WHERE setting='account' AND key='userID'").Scan(&id) != nil || id <= 0 {
		return ""
	}
	h := hmac.New(sha256.New, secret)
	h.Write([]byte("hreader/zotero/account/" + strconv.FormatInt(id, 10)))
	return hex.EncodeToString(h.Sum(nil))
}

// Never publish uncommitted edits or the local API credentials.
func SharedZotero(root string) (ZoteroLibrary, error) { return readBaseZotero(root) }
func DownloadFolder(dir string) (string, error)       { return safeFolder(dir) }
