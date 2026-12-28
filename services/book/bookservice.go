package book

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"hreader/services/database"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// BookInfo 书籍信息结构
type BookInfo struct {
	Protected bool   `json:"protected,omitempty"`
	Version   string `json:"version"`
	ID        string `json:"id"`
	Title     string `json:"title"`
	Path      string `json:"path"`
}

// BookService 书籍服务
type BookService struct {
	// Last desktop Zotero listing, guarded by editor. Reading tools never contact Zotero.
	chatZotero     *ZoteroLibrary
	chatZoteroRoot string
	imports        importHistory
	editor         zoteroEditor
	cache          shelfCache
	changes        libraryWatcher
}

func (a *BookService) ChooseDir() (string, error) {
	path, err := application.Get().Dialog.OpenFile().
		SetTitle("选择书籍文件夹").
		CanChooseDirectories(true).
		CanChooseFiles(false).
		PromptForSingleSelection()
	// Wails returns a private Windows dialog error when the user cancels.
	if err != nil && err.Error() == "cancelled by user" {
		return "", nil
	}
	return path, err
}

// ScanBooks: 扫描文件夹
func (a *BookService) ScanBooks(dirPath string) ([]BookInfo, error) {
	s, err := a.ScanShelf(dirPath)
	return s.Books, err
}

type ShelfDirectory struct {
	Protected bool   `json:"protected,omitempty"`
	Path      string `json:"path"`
	Empty     bool   `json:"empty"`
	Version   string `json:"version"`
}

type ShelfListing struct {
	Books       []BookInfo       `json:"books"`
	Directories []ShelfDirectory `json:"directories"`
}

// Record directories during the existing PDF walk, including empty ones.
func (a *BookService) ScanShelf(dirPath string) (ShelfListing, error) {
	listing := ShelfListing{Books: []BookInfo{}, Directories: []ShelfDirectory{}}
	if err := checkLibraryFolder(dirPath); err != nil {
		return listing, err
	}
	index := map[string]int{}
	protected := map[string]bool{}
	_, rootErr := safeFolder(dirPath)
	err := filepath.Walk(dirPath, func(path string, info os.FileInfo, err error) error {
		if i, ok := index[filepath.Dir(path)]; ok {
			listing.Directories[i].Empty = false
		}
		if err != nil {
			if path == dirPath {
				return err
			}
			return nil
		}
		if info.IsDir() {
			protected[path] = rootErr != nil || protected[filepath.Dir(path)] || a.HasZoteroLibrary(path)
		}
		if info.IsDir() && path != dirPath {
			rel, err := filepath.Rel(dirPath, path)
			if err != nil {
				return err
			}
			index[path] = len(listing.Directories)
			listing.Directories = append(listing.Directories, ShelfDirectory{Protected: protected[path], Path: filepath.ToSlash(rel), Empty: true, Version: fileVersion(info)})
		}
		if !info.IsDir() && strings.ToLower(filepath.Ext(path)) == ".pdf" {
			title := strings.TrimSuffix(info.Name(), filepath.Ext(info.Name()))
			listing.Books = append(listing.Books, BookInfo{
				Protected: protected[filepath.Dir(path)], ID: path, Version: fileVersion(info),
				Title: title,
				Path:  path,
			})
		}
		return nil
	})

	return listing, err
}

// LoadPDF: 读取文件内容返回给前端
func (a *BookService) LoadPDF(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// OpenInExplorer: 在资源管理器中打开文件所在目录
func (a *BookService) OpenInExplorer(path string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", "-R", path)
	case "windows":
		cmd = exec.Command("explorer.exe", "/select,", path)
	default:
		cmd = exec.Command("xdg-open", filepath.Dir(path))
	}
	_ = cmd.Run()
}

// SaveReadingProgress: 保存阅读进度（对外 API）
//
// 工作流程：
// 1. 根据文件路径计算 SHA1 哈希
// 2. 调用 database.SaveProgress 保存
//
// 参数：
//   - bookPath: PDF 文件的完整路径
//   - page: 当前页码
//
// 返回：
//   - error: 计算哈希或保存失败时的错误
func (a *BookService) SaveReadingProgress(bookPath string, page int) error {
	// 计算文件哈希
	bookHash, err := CalculateFileHash(bookPath)
	if err != nil {
		return err
	}

	return database.SaveProgress(bookHash, bookPath, page)
}

func (a *BookService) ReadingState(bookPath string) (database.ReadingState, error) {
	hash, err := CalculateFileHash(bookPath)
	if err != nil {
		return database.ReadingState{}, err
	}
	return database.ReadingStateFor(hash)
}

func (a *BookService) SaveReadingState(token string, page int, revision string) (database.ReadingState, error) {
	return database.SaveActiveProgress(token, page, revision)
}

// GetReadingProgress: 获取阅读进度（对外 API）
//
// 工作流程：
// 1. 根据文件路径计算 SHA1 哈希
// 2. 调用 database.Progress 查询
//
// 参数：
//   - bookPath: PDF 文件的完整路径
//
// 返回：
//   - int: 保存的页码（未找到或出错时返回 1）
//
// 注意：
// - 出错时返回默认值 1，不影响正常阅读
// - 前端无需处理错误，直接使用返回值即可
func (a *BookService) GetReadingProgress(bookPath string) int {
	// 计算文件哈希
	bookHash, err := CalculateFileHash(bookPath)
	if err != nil {
		return 1 // 出错时返回默认值
	}

	page, err := database.Progress(bookHash)
	if err != nil {
		return 1
	}
	return page
}

func (a *BookService) BeginReading(path string) (database.ReadingSession, error) {
	hash, err := CalculateFileHash(path)
	if err != nil {
		return database.ReadingSession{}, err
	}
	return database.BeginReading(hash, path)
}
func (a *BookService) TrackReadingPage(token string, page int) error {
	return database.TrackReadingPage(token, page)
}
func (a *BookService) EndReading(token string, page int) error {
	if token == "" || page < 0 {
		return database.ErrRecordChanged
	}
	return database.EndReading(token, page)
}

func (a *BookService) TrackViewport(token string, page int, viewport string) error {
	return database.TrackViewport(token, page, viewport)
}
