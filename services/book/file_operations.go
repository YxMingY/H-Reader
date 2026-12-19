package book

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var fileChanges sync.Mutex

func safeFolder(dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", errors.New("请选择绝对路径")
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if err = checkLibraryFolder(resolved); err != nil {
		return "", err
	}
	for p := resolved; ; p = filepath.Dir(p) {
		if _, err = os.Lstat(filepath.Join(p, "zotero.sqlite")); !os.IsNotExist(err) {
			return "", errors.New("Zotero 数据目录受保护，请在 Zotero 中操作")
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	return resolved, nil
}

func (a *BookService) ChangePDF(id, path, version, action, target string) error {
	fileChanges.Lock()
	defer fileChanges.Unlock()
	root, err := a.folderRoot(id)
	if err != nil {
		return err
	}
	dir, err := safeFolder(filepath.Dir(path))
	if err != nil {
		return err
	}
	src := filepath.Join(dir, filepath.Base(path))
	rel, err := filepath.Rel(root, src)
	if err != nil || !filepath.IsLocal(rel) || !strings.EqualFold(filepath.Ext(src), ".pdf") {
		return errors.New("只能操作当前书库的 PDF")
	}
	info, err := os.Lstat(src)
	if err != nil || !info.Mode().IsRegular() || fileVersion(info) != version {
		return errors.New("文件已变化或为链接，请刷新后重试")
	}
	var dest string
	switch action {
	case "trash":
		return trashPDF(src)
	case "move", "copy":
		folder, err := safeFolder(target)
		if err != nil {
			return err
		}
		if !inside(root, folder) {
			return errors.New("只能移动到当前书库内")
		}
		dest = filepath.Join(folder, info.Name())
	case "rename":
		name := strings.TrimSpace(target)
		if name == "" || !filepath.IsLocal(name) || strings.ContainsAny(name, "/\\:") || name == "." || name == ".." {
			return errors.New("文件名无效")
		}
		if !strings.EqualFold(filepath.Ext(name), ".pdf") {
			name += filepath.Ext(src)
		}
		dest = filepath.Join(dir, name)
	default:
		return errors.New("未知文件操作")
	}
	if src == dest {
		return nil
	}
	if action == "copy" {
		return copyPDF(src, dest, info)
	}
	if err = movePDF(src, dest, info); err != nil {
		return err
	}
	if db, e := a.cache.open(); e == nil {
		_, _ = db.Exec("UPDATE OR REPLACE files SET path=?,version=? WHERE path=? AND version=?", dest, currentVersion(dest), src, version)
	}
	return nil
}

// Link creates the destination exclusively. On another volume copy into
// an exclusive file, flush and recheck the source before unlinking it.
func movePDF(src, dest string, info os.FileInfo) error {
	err := os.Link(src, dest)
	if err != nil && !errors.Is(err, os.ErrExist) {
		if err := copyPDF(src, dest, info); err != nil {
			return err
		}
	} else if err != nil {
		return errors.New("目标文件已存在，未覆盖")
	}
	now, e := os.Lstat(src)
	if e != nil || !os.SameFile(info, now) || fileVersion(now) != fileVersion(info) {
		return errors.New("源文件变化，已保留两份文件")
	}
	return os.Remove(src)
}

func (a *BookService) folderRoot(id string) (string, error) {
	settings, err := a.librarySettings()
	if err != nil {
		return "", err
	}
	root := ""
	for _, entry := range settings.Libraries {
		if entry.ID == id && entry.Kind == folderSource {
			root = entry.Path
		}
	}
	if root == "" {
		return "", errors.New("请先打开普通书库")
	}
	return safeFolder(root)
}

func inside(root, dir string) bool {
	rel, err := filepath.Rel(root, dir)
	return err == nil && filepath.IsLocal(rel)
}

// Folder paths are relative to the registered library. Do not follow an
// alias to a different directory when renaming or trashing it.
func localDirectory(root, rel string) (string, error) {
	if rel == "" {
		return root, nil
	}
	if !filepath.IsLocal(rel) {
		return "", errors.New("目录超出当前书库")
	}
	path := filepath.Join(root, filepath.FromSlash(rel))
	actual, err := safeFolder(path)
	if err != nil {
		return "", err
	}
	if actual != path || !inside(root, actual) {
		return "", errors.New("不能操作链接目录")
	}
	return actual, nil
}

func (a *BookService) ChangeFolder(id, rel, version, action, target string) error {
	fileChanges.Lock()
	defer fileChanges.Unlock()
	root, err := a.folderRoot(id)
	if err != nil {
		return err
	}
	src, err := localDirectory(root, rel)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(target)
	if action == "create" || action == "rename" {
		if !filepath.IsLocal(name) || name == "." || strings.ContainsAny(name, "/\\:") {
			return errors.New("请输入有效的文件夹名称")
		}
	}
	if action == "create" {
		err = os.Mkdir(filepath.Join(src, name), 0755)
		if os.IsExist(err) {
			return errors.New("已存在同名文件夹或文件")
		}
		return err
	}
	if src == root {
		return errors.New("不能操作书库根目录")
	}
	info, err := os.Lstat(src)
	if err != nil || !info.IsDir() || fileVersion(info) != version {
		return errors.New("文件夹已变化，请刷新后重试")
	}
	var dest string
	switch action {
	case "trash":
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		if len(entries) != 0 {
			return errors.New("只能移除空文件夹")
		}
		return trashPDF(src)
	case "rename":
		dest = filepath.Join(filepath.Dir(src), name)
	case "move":
		parent, err := localDirectory(root, target)
		if err != nil {
			return err
		}
		if inside(src, parent) {
			return errors.New("不能移到自身或子目录中")
		}
		dest = filepath.Join(parent, filepath.Base(src))
	default:
		return errors.New("未知操作")
	}
	if src == dest {
		return nil
	}
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		return errors.New("目标位置已存在同名文件夹或文件")
	}
	// Moving an ancestor of a Zotero library would move its database as well.
	if err = filepath.WalkDir(src, func(path string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if strings.EqualFold(d.Name(), "zotero.sqlite") {
			return errors.New("文件夹包含 Zotero 文库，无法移动或重命名")
		}
		return nil
	}); err != nil {
		return err
	}
	if err = os.Rename(src, dest); err != nil {
		return err
	}
	if db, e := a.cache.open(); e == nil {
		prefix := src + string(filepath.Separator)
		_, _ = db.Exec("UPDATE OR REPLACE files SET path=? || substr(path,length(?)+1) WHERE substr(path,1,length(?))=?", dest, src, prefix, prefix)
	}
	return nil
}

func copyPDF(src, dest string, info os.FileInfo) error {
	in, e := os.Open(src)
	if e != nil {
		return e
	}
	defer in.Close()
	out, e := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if e != nil {
		return e
	}
	n, e := io.Copy(out, in)
	if e == nil {
		e = out.Sync()
	}
	closeErr := out.Close()
	if e != nil || closeErr != nil || n != info.Size() {
		os.Remove(dest)
		return errors.New("复制未完成，已保留源文件")
	}
	return nil
}
