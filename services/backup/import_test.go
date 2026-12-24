package backup

import (
	"archive/zip"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"hreader/services/book"
	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/storage"
)

func preview(t *testing.T, path, mode string) (*Import, Preview) {
	t.Helper()
	job, err := Prepare(t.Context(), path)
	must(t, err)
	t.Cleanup(job.Close)
	p, err := job.Preview(t.Context(), mode)
	must(t, err)
	return job, p
}

func TestImportIndependentProfiles(t *testing.T) {
	root, paths := fixture(t)
	path := filepath.Join(root, "full.hreader")
	must(t, Export(t.Context(), path, Options{Full: true, Providers: true, Preferences: true}, nil))
	hash, err := book.CalculateFileHash(paths[0])
	must(t, err)
	target := t.TempDir()
	for _, key := range []string{"HOME", "APPDATA", "USERPROFILE", "XDG_CONFIG_HOME"} {
		t.Setenv(key, target)
	}
	cfg, err := config.LoadConfig()
	must(t, err)
	must(t, cfg.UpdateAPISettings(func(api *config.APISettings) error {
		api.Profiles = []config.APIProfile{{ID: "local", Provider: "custom", BaseURL: "http://127.0.0.1", APIKey: "local-key"}}
		return nil
	}))
	job, p := preview(t, path, "merge")
	if len(p.Conflicts) != 0 || p.Books != 3 || p.Added == 0 {
		t.Fatal(p)
	}
	if _, err := database.Progress(hash); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("preview changed data")
	}
	_, err = job.Commit(t.Context(), nil, true)
	must(t, err)
	must(t, database.Close())
	cfg, err = config.LoadConfig()
	must(t, err)
	keys := make(map[string]string)
	for _, profile := range cfg.API.Profiles {
		keys[profile.ID] = profile.APIKey
	}
	if len(cfg.API.Profiles) != 2 || keys["local"] != "local-key" || keys["synthetic-id"] != "synthetic-private" {
		t.Fatal("merge did not preserve both independent custom profiles and their keys")
	}
	prefs, err := (&config.PreferenceService{}).Initialize(nil)
	must(t, err)
	if prefs["theme"] != "dark" || prefs["hreader.pdfReadingMode"] != "allowed" {
		t.Fatal(prefs)
	}
	if n, _ := database.Progress(hash); n != 4 {
		t.Fatal(n)
	}
	var out struct {
		Messages []struct{ Attachments []string }
	}
	must(t, (database.Session{ID: "first", Book: hash}).Load(&out))
	if out.Messages[0].Attachments[0] != "data:image/png;base64,QUJD" {
		t.Fatal("asset lost")
	}
	_, p = preview(t, path, "merge")
	if p.Added+p.Updated+p.Deleted+p.Branches+len(p.Conflicts) != 0 {
		t.Fatal("replay", p)
	}
}

func TestRestoreAndStale(t *testing.T) {
	root, paths := fixture(t)
	path := filepath.Join(root, "book.hreader")
	must(t, Export(t.Context(), path, Options{Paths: paths[:1]}, nil))
	hash, err := book.CalculateFileHash(paths[0])
	must(t, err)
	other, err := book.CalculateFileHash(paths[1])
	must(t, err)
	must(t, database.SaveProgress(hash, paths[0], 10))
	must(t, database.SaveProgress(other, paths[1], 8))
	job, p := preview(t, path, "new")
	if p.Added+p.Updated+p.Deleted != 0 {
		t.Fatal(p)
	}
	must(t, database.SaveProgress(hash, paths[0], 11))
	if _, err = job.Commit(t.Context(), nil, false); !errors.Is(err, database.ErrPreviewStale) {
		t.Fatal(err)
	}
	_, err = job.Preview(t.Context(), "restore")
	must(t, err)
	saved, err := job.Commit(t.Context(), nil, false)
	must(t, err)
	if n, _ := database.Progress(hash); n != 4 {
		t.Fatal(n)
	}
	if n, _ := database.Progress(other); n != 8 {
		t.Fatal("other book overwritten")
	}
	undo, _ := preview(t, saved, "restore")
	_, err = undo.Commit(t.Context(), nil, false)
	must(t, err)
	if n, _ := database.Progress(hash); n != 11 {
		t.Fatal("undo failed")
	}
}

func TestRejectMalformed(t *testing.T) {
	root, _ := fixture(t)
	path := filepath.Join(root, "ok.hreader")
	must(t, Export(t.Context(), path, Options{Full: true}, nil))
	for _, extra := range []string{"../outside", "manifest.json", "assets/wrong"} {
		entries := unpack(t, path)
		dst := filepath.Join(root, "bad.hreader")
		f, err := os.Create(dst)
		must(t, err)
		z := zip.NewWriter(f)
		entries["data/snapshot.db"][0] ^= 1
		for key, data := range entries {
			w, e := z.Create(key)
			must(t, e)
			_, e = w.Write(data)
			must(t, e)
		}
		w, err := z.Create(extra)
		must(t, err)
		_, err = w.Write([]byte("invalid"))
		must(t, err)
		must(t, z.Close())
		must(t, f.Close())
		if j, e := Prepare(t.Context(), dst); e == nil {
			j.Close()
			t.Fatal(extra)
		}
	}
}

func TestImportTransactionFailure(t *testing.T) {
	root, _ := fixture(t)
	target := filepath.Join(root, "check.db")
	must(t, os.WriteFile(target, nil, 0600))
	snap, err := database.SnapshotTo(t.Context(), target, nil, true, true)
	must(t, err)
	fail := errors.New("stop")
	err = database.CommitImport(snap, map[string][]byte{"data/providers.json": []byte("{}")}, func(tx *sql.Tx) error {
		if _, e := tx.Exec("DELETE FROM reading_progress"); e != nil {
			return e
		}
		return fail
	})
	if !errors.Is(err, fail) {
		t.Fatal(err)
	}
	path, err := storage.Path("data", "providers.json")
	must(t, err)
	b, err := os.ReadFile(path)
	must(t, err)
	if string(b) != string(snap.Files["data/providers.json"]) {
		t.Fatal("configuration changed")
	}
	versions, err := database.Versions("reading_progress")
	must(t, err)
	if len(versions) != 3 {
		t.Fatal("lost data")
	}
}

func TestBranchSurvivesRestartAndReplay(t *testing.T) {
	root, paths := fixture(t)
	path := filepath.Join(root, "remote.hreader")
	must(t, Export(t.Context(), path, Options{Paths: paths[:1]}, nil))
	hash, err := book.CalculateFileHash(paths[0])
	must(t, err)
	session := database.Session{ID: "first", Book: hash}
	must(t, session.Save(map[string]any{"session_id": "first", "messages": []any{map[string]string{"content": "replacement"}}}))
	job, p := preview(t, path, "merge")
	if p.Branches != 1 {
		t.Fatal(p)
	}
	_, err = job.Commit(t.Context(), nil, false)
	must(t, err)
	must(t, database.Close())
	_, err = config.LoadConfig()
	must(t, err)
	sessions, err := database.Headers[map[string]any](hash, false)
	must(t, err)
	if len(sessions) != 2 {
		t.Fatal("missing branch")
	}
	for _, header := range sessions {
		var data struct{ Messages []struct{ Content string } }
		id := header["session_id"].(string)
		must(t, (database.Session{ID: id, Book: hash}).Load(&data))
		if len(data.Messages) != 1 || (id == "first") != (data.Messages[0].Content == "replacement") {
			t.Fatal(id, data)
		}
	}
	_, p = preview(t, path, "merge")
	if p.Branches+p.Added+p.Updated+p.Deleted != 0 {
		t.Fatal("repeat", p)
	}
}

func TestRejectChecksumAndExecutableSchema(t *testing.T) {
	root, _ := fixture(t)
	path := filepath.Join(root, "original.hreader")
	must(t, Export(t.Context(), path, Options{Full: true}, nil))
	for _, alter := range []bool{false, true} {
		entries := unpack(t, path)
		dbfile := filepath.Join(t.TempDir(), "external.db")
		const name = "data/snapshot.db"
		if alter {
			must(t, os.WriteFile(dbfile, entries[name], 0600))
			db, err := sql.Open("sqlite", dbfile)
			must(t, err)
			_, err = db.Exec("CREATE VIEW unexpected AS SELECT hash FROM books")
			must(t, err)
			must(t, db.Close())
			entries[name], err = os.ReadFile(dbfile)
			must(t, err)
			var sums map[string]checksum
			must(t, json.Unmarshal(entries["checksums.json"], &sums))
			sums[name] = checksum{fmt.Sprintf("%x", sha256.Sum256(entries[name])), int64(len(entries[name]))}
			entries["checksums.json"], err = json.Marshal(sums)
			must(t, err)
		} else {
			entries[name][0] ^= 1
		}
		dest := filepath.Join(root, "tampered.hreader")
		f, err := os.Create(dest)
		must(t, err)
		z := zip.NewWriter(f)
		for entry, b := range entries {
			w, err := z.Create(entry)
			must(t, err)
			_, err = w.Write(b)
			must(t, err)
		}
		must(t, z.Close())
		must(t, f.Close())
		if j, err := Prepare(t.Context(), dest); err == nil {
			j.Close()
			t.Fatal("invalid snapshot accepted")
		}
	}
}

func TestRestoreEmptyProfileWithoutPDF(t *testing.T) {
	root, paths := fixture(t)
	archive := filepath.Join(root, "restore.hreader")
	must(t, Export(t.Context(), archive, Options{Full: true, Providers: true}, nil))
	dst := t.TempDir()
	must(t, database.Open(dst, true))
	job, p := preview(t, archive, "restore")
	id := job.snap.Device
	if p.Books != 3 || job.manifest.Device == id {
		t.Fatal("unexpected profile")
	}
	_, err := job.Commit(t.Context(), nil, false)
	must(t, err)
	must(t, database.Close())
	must(t, database.Open(dst, false))
	second, _ := preview(t, archive, "merge")
	if second.snap.Device != id {
		t.Fatal("changed device identity")
	}
	data, err := os.ReadFile(paths[0])
	must(t, err)
	moved := filepath.Join(dst, "renamed.pdf")
	must(t, os.WriteFile(moved, data, 0600))
	h, err := book.CalculateFileHash(moved)
	must(t, err)
	if n, err := database.Progress(h); err != nil || n != 4 {
		t.Fatal(n, err)
	}
}
