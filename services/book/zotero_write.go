package book

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

type ZoteroTarget struct {
	Key     string `json:"key"`
	Title   string `json:"title"`
	Author  string `json:"author"`
	Version int64  `json:"version"`
}
type ZoteroChange struct {
	Action        string `json:"action"`
	Key           string `json:"key"`
	Version       int64  `json:"version"`
	Name          string `json:"name"`
	Source        string `json:"source"`
	Target        string `json:"target"`
	TargetVersion int64  `json:"targetVersion"`
}
type ZoteroResult struct {
	Done    int    `json:"done"`
	Problem string `json:"problem"`
	Undo    string `json:"undo"`
}

var zKey = regexp.MustCompile(`^[A-Z0-9]{8}$`)

func regularItem(t string) bool {
	return t != "" && t != "attachment" && t != "annotation" && t != "note"
}

type zObject struct {
	Version *int64
	Data    struct {
		MD5, Key, Name, Title, ItemType, ContentType, Filename, LinkMode string
		ParentItem, ParentCollection                                     any
		Collections                                                      []string
		Deleted                                                          json.RawMessage
	}
}

func (api zoteroLocalAPI) object(kind, key string) (zObject, error) {
	var o zObject
	if !zKey.MatchString(key) {
		return o, errZoteroChanged
	}
	r, err := api.get(context.Background(), "/"+kind+"/"+key)
	if err != nil {
		return o, err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 || json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&o) != nil || o.Data.Key != key || o.Version == nil || zoteroItemDeleted(o.Data.Deleted) {
		return o, errZoteroChanged
	}
	return o, nil
}

type zPatch struct {
	kind, key, field string
	version          int64
	value, previous  any
}

func (api zoteroLocalAPI) plan(c ZoteroChange) (zPatch, error) {
	var p zPatch
	c.Name = strings.TrimSpace(c.Name)
	if c.Action == "create" || c.Action == "rename" || c.Action == "title" || c.Action == "attachmentTitle" {
		if c.Name == "" {
			return p, errors.New("名称不能为空")
		}
	}
	if c.Action == "create" || c.Action == "nest" || c.Action == "add" || c.Action == "move" {
		if c.Target == "" && (c.Action == "move" || c.Action == "add") {
			return p, errZoteroChanged
		}
		seen := map[string]bool{c.Key: true}
		for k := c.Target; k != ""; {
			if seen[k] {
				return p, errors.New("不能移到自身或子分类")
			}
			seen[k] = true
			target, err := api.object("collections", k)
			if err != nil {
				return p, err
			}
			if c.Action != "nest" {
				break
			}
			k, _ = target.Data.ParentCollection.(string)
		}
	}
	if c.Action == "create" {
		return zPatch{kind: "collections", value: map[string]any{"name": c.Name, "parentCollection": zParent(c.Target)}}, nil
	}
	p.kind = "items"
	if c.Action == "rename" || c.Action == "nest" || c.Action == "trashCollection" {
		p.kind = "collections"
	}
	p.key = c.Key
	p.version = c.Version
	o, err := api.object(p.kind, p.key)
	if err != nil {
		return p, err
	}
	if *o.Version != p.version {
		return p, errZoteroChanged
	}
	d := o.Data
	parent, _ := d.ParentItem.(string)
	attachment := d.ItemType == "attachment" && (d.LinkMode == "imported_file" || d.LinkMode == "imported_url") && (d.ContentType == "application/pdf" || strings.HasSuffix(strings.ToLower(d.Filename), ".pdf"))
	if p.kind == "items" && !regularItem(d.ItemType) && !attachment {
		return p, errZoteroChanged
	}
	switch c.Action {
	case "rename":
		p.field, p.value, p.previous = "name", c.Name, d.Name
	case "nest":
		p.field, p.value, p.previous = "parentCollection", zParent(c.Target), d.ParentCollection
	case "trashCollection", "trashItem", "trashAttachment":
		if c.Action == "trashAttachment" && !attachment || c.Action == "trashItem" && attachment {
			return p, errZoteroChanged
		}
		p.field, p.value = "deleted", true
	case "title", "attachmentTitle":
		if (c.Action == "attachmentTitle") != attachment {
			return p, errZoteroChanged
		}
		p.field, p.value, p.previous = "title", c.Name, d.Title
	case "move", "add", "remove":
		if parent != "" {
			return p, errZoteroChanged
		}
		next := append([]string{}, d.Collections...)
		if c.Action != "add" {
			if !slices.Contains(next, c.Source) || c.Source == c.Target {
				return p, errZoteroChanged
			}
			next = slices.DeleteFunc(next, func(k string) bool { return k == c.Source })
		}
		if c.Action != "remove" && !slices.Contains(next, c.Target) {
			next = append(next, c.Target)
		}
		p.field, p.value, p.previous = "collections", next, append([]string{}, d.Collections...)
	case "reassign":
		if !attachment || parent == c.Target || parent != c.Source {
			return p, errZoteroChanged
		}
		target, err := api.object("items", c.Target)
		if err != nil || !regularItem(target.Data.ItemType) || *target.Version != c.TargetVersion {
			return p, errZoteroChanged
		}
		p.field, p.value = "parentItem", c.Target
	default:
		return p, errors.New("不支持此操作")
	}
	return p, nil
}
func zParent(k string) any {
	if k == "" {
		return false
	}
	return k
}

func (a *BookService) ChangeZotero(id, server string, changes []ZoteroChange, undo string) (ZoteroResult, error) {
	e := &a.editor
	e.Lock()
	defer e.Unlock()
	settings, err := a.librarySettings()
	if err != nil {
		return ZoteroResult{}, err
	}
	for _, entry := range settings.Libraries {
		if settings.LastLibraryID == id && entry.ID == id && entry.Kind == zoteroSource && server == "offline" {
			return e.offlineChange(id, entry.Path, changes, undo)
		}
		if settings.LastLibraryID == id && entry.ID == id && entry.Kind == zoteroSource && server != "" && zoteroIdentity(entry.Path) == server {
			api := newZoteroLocalAPI()
			api.server = server
			return e.apply(api, changes, undo)
		}
	}
	return ZoteroResult{}, errZoteroChanged
}
func (e *zoteroEditor) apply(api zoteroLocalAPI, changes []ZoteroChange, undo string) (ZoteroResult, error) {
	var result ZoteroResult
	if e.server != api.server {
		e.server = api.server
		e.token = ""
		e.ticket = ""
		e.undo = nil
	}
	var plans []zPatch
	if undo != "" {
		if undo != e.ticket {
			return result, errZoteroChanged
		}
		plans = e.undo
	} else {
		for _, c := range changes {
			p, err := api.plan(c)
			if err != nil {
				return result, err
			}
			if !reflect.DeepEqual(p.value, p.previous) {
				plans = append(plans, p)
			}
		}
	}
	if len(plans) == 0 {
		return result, errors.New("没有需要更改的内容")
	}
	var inverses []zPatch
	for _, p := range plans {
		if err := e.execute(api, p); err != nil {
			result.Problem = err.Error()
			break
		}
		result.Done++
		if p.previous != nil && undo == "" {
			after, err := api.object(p.kind, p.key)
			if err != nil || *after.Version <= p.version || *after.Version != e.lastVersion {
				result.Problem = "已保存，版本已变化，无法撤销"
				break
			}
			p.version = *after.Version
			p.value = p.previous
			p.previous = nil
			inverses = append(inverses, p)
		}
	}
	if result.Done > 0 {
		e.ticket = ""
		e.undo = nil
		if len(inverses) > 0 {
			e.undo = inverses
			e.ticket = uuid.NewString()
			result.Undo = e.ticket
		}
	}
	return result, nil
}
func (e *zoteroEditor) execute(api zoteroLocalAPI, p zPatch) error {
	if err := e.authorize(api); err != nil {
		return err
	}
	if p.key == "" {
		var reply struct{ Success map[string]string }
		if err := e.send(api, "/collections", []any{p.value}, &reply); err != nil {
			return err
		}
		if reply.Success["0"] == "" {
			return errors.New("Zotero 未创建分类")
		}
		return nil
	}
	obj, err := api.object(p.kind, p.key)
	if err != nil || *obj.Version != p.version {
		return errZoteroChanged
	}
	return e.send(api, fmt.Sprintf("/%s/%s", p.kind, p.key), map[string]any{"version": p.version, p.field: p.value}, nil)
}
