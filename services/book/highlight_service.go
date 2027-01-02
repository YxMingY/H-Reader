package book

import (
	"errors"
	"time"

	"hreader/services/database"

	"github.com/google/uuid"
)

type HighlightRect struct {
	PageNum int     `json:"pageNum"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Width   float64 `json:"width"`
	Height  float64 `json:"height"`
}

type Highlight struct {
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id"`
	Color     string          `json:"color"`
	CreatedAt int64           `json:"createdAt"`
	Rects     []HighlightRect `json:"rects"`
}

type HighlightService struct{}

func (s *HighlightService) GetHighlights(bookPath string) ([]Highlight, error) {
	hash, err := CalculateFileHash(bookPath)
	if err != nil {
		return nil, err
	}
	return database.Records[Highlight](database.Highlights, hash)
}

func (s *HighlightService) AddHighlight(bookPath string, rects []HighlightRect, text string) (Highlight, error) {
	if len(rects) == 0 {
		return Highlight{}, errors.New("没有可高亮的文本")
	}
	for _, rect := range rects {
		if !(rect.PageNum > 0 && rect.X >= 0 && rect.Y >= 0 &&
			rect.Width > 0 && rect.Height > 0 &&
			rect.X+rect.Width <= 1.000000001 && rect.Y+rect.Height <= 1.000000001) {
			return Highlight{}, errors.New("无效的高亮坐标")
		}
	}
	hash, err := CalculateFileHash(bookPath)
	if err != nil {
		return Highlight{}, err
	}
	highlight := Highlight{ID: uuid.NewString(), Color: "yellow", CreatedAt: time.Now().UnixMilli(), Rects: rects, Text: text}
	if err := database.ChangeRecord(database.Highlights, hash, highlight.ID, func([]byte) (any, error) { return highlight, nil }); err != nil {
		return Highlight{}, err
	}
	return highlight, nil
}

func (s *HighlightService) RemoveHighlight(bookPath, id string) error {
	hash, err := CalculateFileHash(bookPath)
	if err != nil {
		return err
	}
	return database.ChangeRecord(database.Highlights, hash, id, func([]byte) (any, error) { return nil, nil })
}
