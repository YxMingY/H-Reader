package book

import (
	"encoding/json"
	"fmt"

	"hreader/services/database"
)

// Annotation 大头针数据结构
type Annotation struct {
	NodeID           string            `json:"nodeId,omitempty"`
	SelectionRegions []SelectionRegion `json:"selectionRegions,omitempty"`
	UnderlineHidden  bool              `json:"underlineHidden,omitempty"`
	ID               string            `json:"id"`             // 唯一标识
	SessionID        string            `json:"sessionId"`      // 关联的会话 ID
	MessageIndex     int               `json:"messageIndex"`   // 消息在会话中的索引位置
	PageNum          int               `json:"pageNum"`        // PDF 页码
	X                float64           `json:"x"`              // X 坐标（归一化，0-1）
	Y                float64           `json:"y"`              // Y 坐标（归一化，0-1）
	CreatedAt        int64             `json:"createdAt"`      // 创建时间戳
	Note             string            `json:"note,omitempty"` // 可选的备注文字
}

// AnnotationService 大头针服务
type AnnotationService struct{}

func (s *AnnotationService) AddAnnotation(bookPath string, annotation Annotation) error {
	hash, err := CalculateFileHash(bookPath)
	if err != nil {
		return err
	}
	return database.ChangeRecord(database.Annotations, hash, annotation.ID, func([]byte) (any, error) { return annotation, nil })
}

func (s *AnnotationService) GetAnnotations(bookPath string) ([]Annotation, error) {
	hash, err := CalculateFileHash(bookPath)
	if err != nil {
		return nil, err
	}
	return database.Records[Annotation](database.Annotations, hash)
}

func (s *AnnotationService) RemoveAnnotation(bookPath, id string) error {
	hash, err := CalculateFileHash(bookPath)
	if err != nil {
		return err
	}
	return database.ChangeRecord(database.Annotations, hash, id, func(raw []byte) (any, error) {
		if raw == nil {
			return nil, fmt.Errorf("未找到 ID 为 %s 的大头针", id)
		}
		return nil, nil
	})
}

func (s *AnnotationService) SetAnnotationUnderlineHidden(bookPath, id string, hidden bool) error {
	hash, err := CalculateFileHash(bookPath)
	if err != nil {
		return err
	}
	return database.ChangeRecord(database.Annotations, hash, id, func(raw []byte) (any, error) {
		if raw == nil {
			return nil, fmt.Errorf("未找到 ID 为 %s 的大头针", id)
		}
		var a Annotation
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, err
		}
		a.UnderlineHidden = hidden
		return a, nil
	})
}

// UpdateAnnotation 更新大头针（对外 API）
//
// 参数：
//   - bookPath: PDF 文件的完整路径
//   - annotation: 更新后的大头针数据
//
// 返回：
//   - error: 操作失败时的错误
func (s *AnnotationService) UpdateAnnotation(bookPath string, annotation Annotation) error {
	// 复用 AddAnnotation 的逻辑（它会检查 ID 并更新）
	return s.AddAnnotation(bookPath, annotation)
}

// AnnotationsForSession reads pins by content hash, including when the PDF moved.
func AnnotationsForSession(bookHash, sessionID string, from int) ([]Annotation, error) {
	all, err := database.Records[Annotation](database.Annotations, bookHash)
	if err != nil {
		return nil, err
	}
	result := []Annotation{}
	for _, pin := range all {
		if pin.SessionID == sessionID && pin.MessageIndex >= from {
			result = append(result, pin)
		}
	}
	return result, nil
}
