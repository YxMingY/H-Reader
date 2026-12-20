package book

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var yearPattern = regexp.MustCompile(`[12][0-9]{3}`)

type ZoteroCollection struct {
	Key      string `json:"key"`
	Version  int64  `json:"version"`
	ID       int64  `json:"id"`
	ParentID int64  `json:"parentId"`
	Name     string `json:"name"`
}

type ZoteroPDF struct {
	AttachmentTitle   string `json:"attachmentTitle"`
	AttachmentVersion int64  `json:"attachmentVersion"`
	OwnerVersion      int64  `json:"ownerVersion"`
	Owner             string `json:"owner"`
	Key               string `json:"key"`
	Author            string `json:"author"`
	Year              string `json:"year"`

	Book          BookInfo `json:"book"`
	Filename      string   `json:"filename"`
	CollectionIDs []int64  `json:"collectionIds"`
}

type ZoteroLibrary struct {
	MissingPDFs   []ZoteroPDF        `json:"missingPDFs"`
	Pending       []string           `json:"pending"`
	SyncError     string             `json:"syncError"`
	Offline       bool               `json:"offline"`
	Server        string             `json:"server"`
	Targets       []ZoteroTarget     `json:"targets"`
	Collections   []ZoteroCollection `json:"collections"`
	PDFs          []ZoteroPDF        `json:"pdfs"`
	Missing       int                `json:"missing"`
	LocalAPISetup string             `json:"localApiSetup,omitempty"`
}

func (a *BookService) HasZoteroLibrary(dir string) bool {
	if dir == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, "zotero.sqlite"))
	// An unreadable database should still surface a useful error when opened.
	return os.IsPermission(err) || (err == nil && info.Mode().IsRegular())
}

func readBaseZotero(dir string) (ZoteroLibrary, error) {
	api := newZoteroLocalAPI()
	if id := zoteroIdentity(dir); id != "" {
		api.server = id
		lib, apiErr := api.readLibrary(dir)
		if apiErr == nil {
			return lib, nil
		}
		// Keep the instance guard on the locked-database fallback.
		if lib, err := readZoteroSQLite(dir); err == nil {
			return lib, nil
		}
		if errors.Is(apiErr, errZoteroLocalAPIDisabled) {
			return ZoteroLibrary{LocalAPISetup: "disabled"}, nil
		}
		return ZoteroLibrary{LocalAPISetup: "unavailable"}, nil
	}
	return readZoteroLibrary(dir, api)
}

func readZoteroLibrary(dir string, api zoteroLocalAPI) (ZoteroLibrary, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return ZoteroLibrary{}, err
	}
	library, err := readZoteroSQLite(root)
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() & 0xff {
		case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
			library, err = api.readLibrary(root)
			switch {
			case errors.Is(err, errZoteroLocalAPIDisabled):
				return ZoteroLibrary{LocalAPISetup: "disabled"}, nil
			case errors.Is(err, errZoteroLocalAPIUnavailable):
				return ZoteroLibrary{LocalAPISetup: "unavailable"}, nil
			}
		}
	}
	if err != nil {
		return ZoteroLibrary{}, fmt.Errorf("无法读取 Zotero 文库：%w", err)
	}
	return library, nil
}

func readZoteroSQLite(root string) (ZoteroLibrary, error) {
	var library ZoteroLibrary
	databasePath := filepath.ToSlash(filepath.Join(root, "zotero.sqlite"))
	if !strings.HasPrefix(databasePath, "/") {
		databasePath = "/" + databasePath
	}
	dsn := url.URL{Scheme: "file", Path: databasePath, RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(500)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return library, err
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return library, err
	}
	defer tx.Rollback()

	collections, err := readZoteroCollections(ctx, tx)
	if err != nil {
		return library, err
	}
	var absent []ZoteroPDF
	pdfs, missing, err := readZoteroPDFs(ctx, tx, root, &absent)
	if err != nil {
		return library, err
	}
	// The shelf uses these IDs for selection and expanded ancestors. Keep them
	// identical when Zotero starts or stops and the read source changes.
	ids := make(map[int64]int64, len(collections))
	for i, c := range collections {
		id, err := zoteroCollectionID(c.Key)
		if err != nil {
			return library, err
		}
		ids[c.ID] = id
		collections[i].ID = id
	}
	for i, c := range collections {
		if c.ParentID != 0 {
			if parent, ok := ids[c.ParentID]; ok {
				collections[i].ParentID = parent
			}
		}
	}
	for _, group := range [][]ZoteroPDF{pdfs, absent} {
		for _, pdf := range group {
			for j, id := range pdf.CollectionIDs {
				if mapped, ok := ids[id]; ok {
					pdf.CollectionIDs[j] = mapped
				}
			}
		}
	}
	lib := ZoteroLibrary{MissingPDFs: absent, Offline: true, Collections: collections, PDFs: pdfs, Missing: missing}
	seen := map[string]bool{}
	for _, p := range pdfs {
		if p.Owner != p.Key && !seen[p.Owner] {
			lib.Targets = append(lib.Targets, ZoteroTarget{Key: p.Owner, Title: p.Book.Title, Version: p.OwnerVersion})
			seen[p.Owner] = true
		}
	}
	return lib, nil
}

// Zotero 10 local writes compare clientVersion. The sync version is
// independent, even when no edits happened between closing and reopening Zotero.
func localVersionColumn(ctx context.Context, tx *sql.Tx, table string) (string, error) {
	var ok bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name='clientVersion' COLLATE NOCASE)", table).Scan(&ok); err != nil {
		return "", err
	}
	if ok {
		return "clientVersion", nil
	}
	return "version", nil // pre-10 schema
}

func readZoteroCollections(ctx context.Context, tx *sql.Tx) ([]ZoteroCollection, error) {
	v, err := localVersionColumn(ctx, tx, "collections")
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT c.collectionID, COALESCE(c.parentCollectionID, 0), c.collectionName, c.key,c.`+v+`
		FROM collections c JOIN libraries l USING (libraryID)
		WHERE l.type = 'user'
			AND NOT EXISTS (SELECT 1 FROM deletedCollections x WHERE x.collectionID = c.collectionID)
		ORDER BY c.collectionName COLLATE NOCASE, c.collectionID`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	collections := []ZoteroCollection{}
	for rows.Next() {
		var collection ZoteroCollection
		if err := rows.Scan(&collection.ID, &collection.ParentID, &collection.Name, &collection.Key, &collection.Version); err != nil {
			return nil, err
		}
		collections = append(collections, collection)
	}
	return collections, rows.Err()
}

func readZoteroPDFs(ctx context.Context, tx *sql.Tx, root string, absent *[]ZoteroPDF) ([]ZoteroPDF, int, error) {
	v, err := localVersionColumn(ctx, tx, "items")
	if err != nil {
		return nil, 0, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT i.itemID, i.key, owner.key,i.`+v+`,owner.`+v+`, COALESCE((SELECT v.value FROM itemData ad JOIN itemDataValues v USING(valueID) WHERE ad.itemID=i.itemID AND ad.fieldID=(SELECT fieldID FROM fieldsCombined WHERE fieldName='title')),''), a.path, COALESCE(title.value, ''), COALESCE(c.collectionID, 0)
		FROM itemAttachments a
		JOIN items i USING (itemID)
		JOIN items owner ON owner.itemID=COALESCE(a.parentItemID,i.itemID)
		JOIN libraries l ON l.libraryID=i.libraryID
		LEFT JOIN itemData d ON d.itemID = COALESCE(a.parentItemID, i.itemID)
			AND d.fieldID = (SELECT fieldID FROM fieldsCombined WHERE fieldName = 'title')
		LEFT JOIN itemDataValues title USING (valueID)
		LEFT JOIN collectionItems ci ON ci.itemID = COALESCE(a.parentItemID, i.itemID)
		LEFT JOIN collections c ON c.collectionID = ci.collectionID AND c.libraryID = i.libraryID
		WHERE l.type = 'user' AND a.linkMode IN (0, 1)
			AND a.path LIKE 'storage:%'
			AND (a.contentType = 'application/pdf' OR a.path LIKE '%.pdf')
			AND NOT EXISTS (SELECT 1 FROM deletedItems x WHERE x.itemID IN (i.itemID, a.parentItemID))
		ORDER BY i.itemID, c.collectionID`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	pdfs := []ZoteroPDF{}
	missing := 0
	var previousID int64
	var pdf *ZoteroPDF
	for rows.Next() {
		var id, collectionID, av, ov int64
		var at string
		var owner, key, storedPath, title string
		if err := rows.Scan(&id, &key, &owner, &av, &ov, &at, &storedPath, &title, &collectionID); err != nil {
			return nil, 0, err
		}
		if id != previousID {
			previousID, pdf = id, nil
			filename := strings.TrimPrefix(storedPath, "storage:")
			if !zoteroPathSegment(key) || !zoteroPathSegment(filename) {
				missing++
				continue
			}
			path := filepath.Join(root, "storage", key, filename)
			if strings.TrimSpace(title) == "" {
				title = filename
			}
			item := ZoteroPDF{Book: BookInfo{Title: title}, AttachmentTitle: at, AttachmentVersion: av, OwnerVersion: ov, Owner: owner, Key: key, Filename: filename, CollectionIDs: []int64{}}
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				missing++
				if os.IsNotExist(err) {
					*absent = append(*absent, item)
					pdf = &(*absent)[len(*absent)-1]
				}
			} else {
				item.Book.ID, item.Book.Path, item.Book.Version = path, path, fileVersion(info)
				pdfs = append(pdfs, item)
				pdf = &pdfs[len(pdfs)-1]
			}
		}
		if pdf != nil && collectionID != 0 {
			pdf.CollectionIDs = append(pdf.CollectionIDs, collectionID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	// Older libraries can lack creator metadata.
	meta, err := tx.QueryContext(ctx, `SELECT i.key, COALESCE(c.lastName,''),COALESCE(v.value,'')
 FROM items i LEFT JOIN itemCreators ic ON ic.itemID=i.itemID AND ic.orderIndex=0
 LEFT JOIN creators c ON c.creatorID=ic.creatorID
 LEFT JOIN itemData d ON d.itemID=i.itemID AND d.fieldID=(SELECT fieldID FROM fieldsCombined WHERE fieldName='date')
 LEFT JOIN itemDataValues v ON v.valueID=d.valueID WHERE i.libraryID IN (SELECT libraryID FROM libraries WHERE type='user')
 AND i.itemID IN (SELECT COALESCE(parentItemID,itemID) FROM itemAttachments)`)
	if err == nil {
		defer meta.Close()
		byKey := map[string][2]string{}
		for meta.Next() {
			var k, author, date string
			if meta.Scan(&k, &author, &date) == nil {
				byKey[k] = [2]string{author, yearPattern.FindString(date)}
			}
		}
		for i := range pdfs {
			m := byKey[pdfs[i].Owner]
			pdfs[i].Author = m[0]
			pdfs[i].Year = m[1]
		}
	}
	return pdfs, missing, nil
}

func zoteroPathSegment(value string) bool {
	return filepath.IsLocal(value) && value != "." && filepath.Base(value) == value && !strings.ContainsRune(value, ':')
}
