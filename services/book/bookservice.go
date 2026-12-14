package book

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"hreader/services/database"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// BookInfo 书籍信息结构
type BookInfo struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Path  string `json:"path"`
}

// BookService 书籍服务
type BookService struct{}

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
	if err := checkLibraryFolder(dirPath); err != nil {
		return nil, err
	}
	books := []BookInfo{}
	err := filepath.Walk(dirPath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			if path == dirPath {
				return err
			}
			return nil
		}
		if !info.IsDir() && strings.ToLower(filepath.Ext(path)) == ".pdf" {
			title := strings.TrimSuffix(info.Name(), filepath.Ext(info.Name()))
			books = append(books, BookInfo{
				ID:    path,
				Title: title,
				Path:  path,
			})
		}
		return nil
	})

	return books, err
}

// LoadPDF: 读取文件内容返回给前端
func (a *BookService) LoadPDF(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// OpenInExplorer: 在资源管理器中打开文件所在目录
func (a *BookService) OpenInExplorer(path string) {
	cmd := exec.Command("explorer.exe", "/select,", path) // Windows 专用
	cmd.Start()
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

func (a *BookService) SaveReadingState(bookPath string, page int, revision string) (database.ReadingState, error) {
	hash, err := CalculateFileHash(bookPath)
	if err != nil {
		return database.ReadingState{}, err
	}
	return database.SaveProgressAtRevision(hash, bookPath, page, revision)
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
