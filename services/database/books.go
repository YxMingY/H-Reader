package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

func ensureBook(tx *sql.Tx, hash string) error {
	_, err := tx.Exec("INSERT INTO books VALUES(?, '{}') ON CONFLICT(hash) DO NOTHING", hash)
	return err
}

func metadata(tx *sql.Tx, hash string, b []byte) error {
	_, err := tx.Exec(`INSERT INTO books VALUES(?,?) ON CONFLICT(hash) DO UPDATE SET metadata=excluded.metadata WHERE metadata<>excluded.metadata`, hash, string(b))
	return err
}

func progress(tx *sql.Tx, hash string, page int, updated string) error {
	_, err := tx.Exec(`INSERT INTO reading_progress VALUES(?,?,?) ON CONFLICT(book_hash) DO UPDATE SET page=excluded.page,updated_at=excluded.updated_at`, hash, page, updated)
	return err
}

func SaveProgress(hash, path string, page int) error {
	return runBusiness(func(_ *Store, tx *sql.Tx) error {
		return saveProgress(tx, hash, path, page)
	})
}

func saveProgress(tx *sql.Tx, hash, path string, page int) error {
	b, err := json.Marshal(map[string]string{"book_hash": hash, "filename": filepath.Base(path)})
	if err != nil {
		return err
	}
	if err = metadata(tx, hash, b); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM reading_viewports WHERE book_hash=?", hash); err != nil {
		return err
	}
	return progress(tx, hash, page, time.Now().UTC().Format(time.RFC3339Nano))
}

type ReadingState struct {
	BookHash string
	Page     int
	Revision string
}

const readingStateSQL = `SELECT coalesce((SELECT page FROM reading_progress WHERE book_hash=?),1),
	coalesce((SELECT change_id FROM record_versions WHERE entity='reading_progress' AND record_id=?),'')`

func ReadingStateFor(hash string) (ReadingState, error) {
	s, err := Current()
	if err != nil {
		return ReadingState{}, err
	}
	out := ReadingState{BookHash: hash}
	err = s.db.QueryRow(readingStateSQL, hash, hash).Scan(&out.Page, &out.Revision)
	return out, err
}

var ErrRecordChanged = errors.New("该记录已在另一处修改，请重新读取后保存")

func SaveProgressAtRevision(hash, path string, page int, revision string) (ReadingState, error) {
	return saveAtRevision(hash, path, page, revision, "")
}

// SaveActiveProgress uses the PDF identity captured at open, avoiding a full
// file read on each pause while scrolling.
func SaveActiveProgress(token string, page int, revision string) (ReadingState, error) {
	if token == "" {
		return ReadingState{}, ErrRecordChanged
	}
	return saveAtRevision("", "", page, revision, token)
}

func saveAtRevision(hash, path string, page int, revision, token string) (ReadingState, error) {
	out := ReadingState{BookHash: hash}
	err := runBusiness(func(s *Store, tx *sql.Tx) error {
		if token != "" {
			if s.reading.token != token {
				return ErrRecordChanged
			}
			hash, path = s.reading.hash, s.reading.path
			out.BookHash = hash
		}
		if err := tx.QueryRow(readingStateSQL, hash, hash).Scan(&out.Page, &out.Revision); err != nil {
			return err
		}
		if out.Revision != revision {
			return ErrRecordChanged
		}
		v := s.reading
		if token == "" || v.hash != hash || v.viewportPage != page {
			v.viewport = ""
		}
		if page == out.Page && v.viewport != "" {
			var same bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM reading_viewports WHERE book_hash=? AND page=? AND viewport=?)", hash, page, v.viewport).Scan(&same); err != nil {
				return err
			}
			if same {
				return nil
			}
		}
		if page == out.Page && v.viewport == "" {
			return nil
		}
		if err := saveProgress(tx, hash, path, page); err != nil {
			return err
		}
		if v.viewport != "" {
			if _, err := tx.Exec("INSERT INTO reading_viewports VALUES(?,?,?)", hash, page, v.viewport); err != nil {
				return err
			}
		}
		return tx.QueryRow(readingStateSQL, hash, hash).Scan(&out.Page, &out.Revision)
	})
	return out, err
}

func Progress(hash string) (int, error) {
	s, err := Current()
	if err != nil {
		return 1, err
	}
	var page int
	err = s.db.QueryRow("SELECT page FROM reading_progress WHERE book_hash=?", hash).Scan(&page)
	return page, err
}

type Collection string

const (
	Notes       Collection = "notes"
	Highlights  Collection = "highlights"
	Annotations Collection = "annotations"
)

func (c Collection) valid() bool { return c == Notes || c == Highlights || c == Annotations }

func Records[T any](c Collection, hash string) ([]T, error) {
	if !c.valid() {
		return nil, errors.New("unknown reading collection")
	}
	s, err := Current()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query("SELECT payload FROM "+string(c)+" WHERE book_hash=? ORDER BY rowid", hash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var b []byte
		var item T
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func putRecord(tx *sql.Tx, c Collection, hash, id string, b []byte, insertOnly bool) error {
	if !c.valid() || id == "" {
		return fmt.Errorf("无效的阅读记录 %s/%s", c, id)
	}
	q := "INSERT INTO " + string(c) + "(book_hash,id,payload) VALUES(?,?,?)"
	if !insertOnly {
		q += " ON CONFLICT(book_hash,id) DO UPDATE SET payload=excluded.payload WHERE payload<>excluded.payload"
	}
	_, err := tx.Exec(q, hash, id, string(b))
	return err
}

// ChangeRecord reads and writes a single record under one transaction.
// Returning nil deletes the record. A missing record is passed as nil.
func ChangeRecord(c Collection, hash, id string, change func([]byte) (any, error)) error {
	_, err := changeRecord(c, hash, id, nil, change)
	return err
}

func ChangeRecordAtRevision(c Collection, hash, id, expected string, change func([]byte) (any, error)) (string, error) {
	return changeRecord(c, hash, id, &expected, change)
}

func changeRecord(c Collection, hash, id string, expected *string, change func([]byte) (any, error)) (string, error) {
	if !c.valid() {
		return "", errors.New("unknown reading collection")
	}
	var revision string
	err := runBusiness(func(_ *Store, tx *sql.Tx) error {
		if expected != nil {
			if err := tx.QueryRow(currentRecordRevision, c, hash+":"+id).Scan(&revision); err != nil {
				return err
			}
			if revision != *expected {
				return ErrRecordChanged
			}
		}
		var old []byte
		err := tx.QueryRow("SELECT payload FROM "+string(c)+" WHERE book_hash=? AND id=?", hash, id).Scan(&old)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		next, err := change(old)
		if err != nil {
			return err
		}
		if next == nil {
			_, err = tx.Exec("DELETE FROM "+string(c)+" WHERE book_hash=? AND id=?", hash, id)
			return err
		}
		if err = ensureBook(tx, hash); err != nil {
			return err
		}
		b, err := json.Marshal(next)
		if err != nil {
			return err
		}
		if err := putRecord(tx, c, hash, id, b, false); err != nil || expected == nil {
			return err
		}
		return tx.QueryRow(currentRecordRevision, c, hash+":"+id).Scan(&revision)
	})
	return revision, err
}

func applyPins(tx *sql.Tx, hash, session string, from *int, pins any) error {
	if err := ensureBook(tx, hash); err != nil {
		return err
	}
	if from != nil {
		if _, err := tx.Exec(`DELETE FROM annotations WHERE book_hash=? AND json_extract(payload,'$.sessionId')=? AND json_extract(payload,'$.messageIndex')>=?`, hash, session, *from); err != nil {
			return err
		}
	}
	b, err := json.Marshal(pins)
	if err != nil {
		return err
	}
	var items []json.RawMessage
	if err = json.Unmarshal(b, &items); err != nil {
		return err
	}
	for _, raw := range items {
		var pin struct{ ID string }
		if err = json.Unmarshal(raw, &pin); err != nil {
			return err
		}
		if err = putRecord(tx, Annotations, hash, pin.ID, raw, false); err != nil {
			return err
		}
	}
	return nil
}

const currentRecordRevision = `SELECT coalesce((SELECT change_id FROM record_versions WHERE entity=? AND record_id=?),'')`

type VersionedRecord struct {
	Content  []byte
	Revision string
}

func RecordsAtRevisions(c Collection, hash string) ([]VersionedRecord, error) {
	if !c.valid() {
		return nil, errors.New("unknown reading collection")
	}
	s, err := Current()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query("SELECT payload,coalesce(v.change_id,'') FROM "+string(c)+` AS r
		LEFT JOIN record_versions v ON v.entity=? AND v.record_id=r.book_hash||':'||r.id
		WHERE r.book_hash=? ORDER BY r.rowid`, c, hash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []VersionedRecord
	for rows.Next() {
		var r VersionedRecord
		if err := rows.Scan(&r.Content, &r.Revision); err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

// The desktop has one active reader. Its token fences late callbacks from a
// previous view of the same book. Only the book hash enters sync metadata.
type readingView struct {
	viewport          string
	viewportPage      int
	token, hash, path string
	page              int
}

type ReadingSession struct {
	Viewport string
	Token    string
	State    ReadingState
}

func BeginReading(hash, path string) (ReadingSession, error) {
	view := ReadingSession{Token: uuid.NewString(), State: ReadingState{BookHash: hash}}
	err := run(func(s *Store, tx *sql.Tx) error {
		if err := tx.QueryRow(readingStateSQL, hash, hash).Scan(&view.State.Page, &view.State.Revision); err != nil {
			return err
		}
		if err := tx.QueryRow("SELECT viewport FROM reading_viewports WHERE book_hash=? AND page=?", hash, view.State.Page).Scan(&view.Viewport); err != nil && err != sql.ErrNoRows {
			return err
		}
		s.reading = readingView{token: view.Token, hash: hash, path: path, page: view.State.Page, viewportPage: view.State.Page, viewport: view.Viewport}
		return nil
	})
	return view, err
}

// Track the visible page even during the debounce interval, for native quit.
func TrackReadingPage(token string, page int) error {
	return run(func(s *Store, _ *sql.Tx) error {
		if token != "" && s.reading.token == token && page >= 0 {
			s.reading.page = page
		}
		return nil
	})
}

// EndReading explicitly records the exit time even if the page did not
// change. A zero page preserves an imported position. Native quit passes -1.
func EndReading(token string, page int) error {
	s, err := Current()
	if err != nil {
		return err
	}
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	v := s.reading
	if v.token == "" || token != v.token && !(token == "" && page == -1) {
		return nil
	}
	if page == -1 {
		page = v.page
	}
	var publish func()
	if page > 0 {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		watch := watchCommittedChanges(tx)
		if err = saveProgress(tx, v.hash, v.path, page); err != nil {
			return err
		}
		if v.viewportPage == page && v.viewport != "" {
			if _, err = tx.Exec("INSERT OR REPLACE INTO reading_viewports VALUES(?,?,?)", v.hash, page, v.viewport); err != nil {
				return err
			}
		}
		publish = watch.collect(tx, CommittedChanges{ReadingClosed: true})
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	s.reading = readingView{}
	if publish != nil {
		publish()
	}
	return nil
}

func TrackViewport(token string, page int, viewport string) error {
	if !ValidViewport(viewport) {
		return errors.New("invalid viewport")
	}
	return run(func(s *Store, _ *sql.Tx) error {
		if token != "" && s.reading.token == token && page > 0 {
			s.reading.viewportPage = page
			s.reading.viewport = viewport
		}
		return nil
	})
}

// ValidViewport accepts the original width-only zoom format as well as relative zoom.
func ValidViewport(raw string) bool {
	var v struct {
		Fit   *bool
		Width float64
		X, Y  *float64
		Ratio *float64
	}
	return len(raw) <= 1024 && json.Unmarshal([]byte(raw), &v) == nil && v.Fit != nil &&
		v.Width >= 200 && v.Width <= 4800 && v.X != nil && v.Y != nil &&
		*v.X >= -100 && *v.X <= 100 && *v.Y >= -100 && *v.Y <= 100 &&
		(v.Ratio == nil || *v.Ratio > 0 && *v.Ratio <= 24)
}
