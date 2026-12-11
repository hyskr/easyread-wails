package server

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/hyskr/easyread/backend/store"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
)

func (w *folderWatch) projects() []Object {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := []Object{}
	for key, opt := range w.roots {
		if opt == nil || opt.Project == "" {
			continue
		}
		seen := map[string]bool{}
		papers := []string{}
		for _, pid := range opt.Members {
			if pid != "" && !seen[pid] {
				seen[pid] = true
				papers = append(papers, pid)
			}
		}
		sort.Strings(papers)
		name := opt.Category
		scan := Object{"state": "ready"}
		if opt.Path != "" {
			name = filepath.Base(opt.Path)
			scan = w.projectScans[key]
			if scan == nil {
				scan = Object{"state": "scanning"}
			}
		}
		var workspace, category any
		if opt.Workspace != "" {
			workspace = opt.Workspace
		}
		if opt.Category != "" {
			category = opt.Category
		}
		out = append(out, Object{"id": opt.Project, "path": opt.Path, "name": name, "papers": papers, "scan": scan, "auto_translate": opt.AutoTranslate, "workspace": workspace, "category": category, "subcategories": append([]string{}, opt.Subcategories...)})
	}
	sort.Slice(out, func(i, j int) bool {
		for _, k := range []string{"path", "category", "id"} {
			a, b := text(out[i][k]), text(out[j][k])
			if a != b {
				return a < b
			}
		}
		return false
	})
	return out
}

func (w *folderWatch) save(roots map[string]*watchOptions) error {
	if err := os.MkdirAll(filepath.Dir(w.path), 0700); err != nil {
		return err
	}
	if err := store.WriteJSON(w.path, roots); err != nil {
		return err
	}
	w.roots = roots
	return nil
}

var workspaceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

func (a *App) configureProjectFolder(raw string, enabled bool, workspace, autoTranslate, category any) (string, error) {
	space, _ := workspace.(string)
	cat, _ := category.(string)
	auto, ok := autoTranslate.(bool)
	if workspace != nil && !workspaceID.MatchString(space) {
		return "", errors.New("Invalid workspace id")
	}
	if autoTranslate != nil && !ok {
		return "", errors.New("auto_translate must be a boolean")
	}
	if category != nil && (strings.TrimSpace(cat) == "" || workspace != nil) {
		return "", errors.New("Invalid category")
	}
	path := strings.TrimSpace(raw)
	categoryOnly := cat != "" && (!enabled || path == "")
	if categoryOnly {
		if enabled && autoTranslate == nil {
			return "", fmt.Errorf("找不到这个文件夹：%s", raw)
		}
		path = ""
	} else {
		if path == "~" || strings.HasPrefix(path, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				path = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
			}
		}
		if !filepath.IsAbs(path) {
			return "", fmt.Errorf("找不到这个文件夹：%s", raw)
		}
		path = filepath.Clean(path)
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			path = resolved
		}
	}
	key := "project:" + path
	if cat != "" {
		key = "project:category:" + cat
	} else if space != "" {
		key = "project:workspace:" + space
	}
	w := &a.watch
	w.changeMu.Lock()
	defer w.changeMu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	old := w.roots[key]
	same := old != nil && old.Path != "" && old.Path == path
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))[:24]
	if old != nil {
		id = old.Project
	}
	roots := maps.Clone(w.roots)
	entry := watchOptions{Project: id, Path: path, Workspace: space, Category: cat, Done: map[string][]int64{}, Members: map[string]string{}}
	switch {
	case categoryOnly:
		if auto {
			entry.AutoTranslate = true
			roots[key] = &entry
		} else {
			delete(roots, key)
		}
	case enabled:
		info, err := os.Stat(path)
		if (err != nil || !info.IsDir()) && !(same && autoTranslate == false) {
			return "", fmt.Errorf("找不到这个文件夹：%s", raw)
		}
		if within(a.Library.Root, path) || within(path, a.Library.Root) {
			return "", errors.New("项目文件夹与文献库目录不能互相包含")
		}
		if same {
			entry = *old
		}
		entry.Category, entry.Workspace = cat, space
		if cat != "" && info != nil && info.IsDir() {
			w.mu.Unlock()
			dirs, err := firstLevelDirs(path)
			w.mu.Lock()
			if err != nil {
				return "", err
			}
			entry.Subcategories = projectSubcategories(cat, dirs)
		}
		if ok && auto != entry.AutoTranslate {
			entry.AutoTranslate = auto
			entry.TranslateBaseline = nil
			if auto {
				w.mu.Unlock()
				_, entry.TranslateBaseline, err = a.walkFolder(path)
				w.mu.Lock()
				if err != nil {
					return "", err
				}
			}
		}
		roots[key] = &entry
	case same:
		delete(roots, key)
	default:
		return id, nil
	}
	if !reflect.DeepEqual(roots[key], old) {
		if err := w.save(roots); err != nil {
			return "", err
		}
		if !same || !enabled {
			delete(w.previous, key)
			delete(w.projectScans, key)
		}
	}
	return id, nil
}
func (a *App) moveProjectCategories(source, target any) error {
	src, _ := source.(string)
	dst, _ := target.(string)
	if strings.TrimSpace(src) == "" || (target != nil && strings.TrimSpace(dst) == "") {
		return errors.New("Invalid category")
	}
	w := &a.watch
	w.changeMu.Lock()
	defer w.changeMu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	roots := maps.Clone(w.roots)
	changed := map[string]*watchOptions{}
	var removed []string
	for key, entry := range w.roots {
		name := entry.Category
		if name != src && !strings.HasPrefix(name, src+"/") {
			continue
		}
		delete(roots, key)
		removed = append(removed, key)
		if dst == "" {
			continue
		}
		updated := *entry
		updated.Category = dst + strings.TrimPrefix(name, src)
		updated.Subcategories = nil
		if !strings.Contains(updated.Category, "/") {
			updated.Subcategories = slices.Clone(entry.Subcategories)
			for i, sub := range updated.Subcategories {
				if suffix, ok := strings.CutPrefix(sub, name+"/"); ok {
					updated.Subcategories[i] = updated.Category + "/" + suffix
				}
			}
		}
		changed["project:category:"+updated.Category] = &updated
	}
	if len(removed) == 0 {
		return nil
	}
	for key := range changed {
		if _, exists := roots[key]; exists {
			return fmt.Errorf("已经有叫“%s”的分类", dst)
		}
	}
	maps.Copy(roots, changed)
	if err := w.save(roots); err != nil {
		return err
	}
	for _, key := range removed {
		delete(w.previous, key)
		delete(w.projectScans, key)
	}
	return nil
}

func (a *App) shouldAutoTranslate(categories []string) bool {
	cats := map[string]bool{}
	for _, category := range categories {
		name := strings.TrimSpace(category)
		cats[name] = true
		if parent, _, ok := strings.Cut(name, "/"); ok {
			cats[parent] = true
		}
	}
	w := &a.watch
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, entry := range w.roots {
		if entry.AutoTranslate && entry.Category != "" && cats[entry.Category] {
			return true
		}
	}
	return false
}

func (a *App) maybeTranslateJoined(ws *store.Workspace, categories []string) (bool, error) {
	if !a.shouldAutoTranslate(categories) {
		return false, nil
	}
	cfg, err := a.Config.Load()
	if err != nil || cfg["engine"] == "none" {
		return false, err
	}
	paper, err := ws.Load("paper")
	if err != nil {
		return false, err
	}
	job, err := ws.Load("job")
	if err != nil || translationState(paper, job) != "queued" {
		return false, err
	}
	scope := ""
	if object(paper["meta"])["source_type"] == "web" {
		scope = "all"
	}
	_, err = a.Jobs.Enqueue(ws, Object{"translate": true, "scope": scope})
	return err == nil, err
}

func applyImportCategory(ws *store.Workspace, category string) (bool, error) {
	cat := clipRunes(strings.TrimSpace(category), 120)
	if cat == "" {
		return false, nil
	}
	_, added, err := ws.PatchItemCategories(Object{"add_category": cat})
	return len(added) > 0, err
}

func catPath(parts ...string) string {
	var segments []string
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			segments = append(segments, clipRunes(strings.ReplaceAll(part, "/", "／"), 40))
		}
	}
	return clipRunes(strings.Join(segments, "/"), 120)
}

func projectCategory(category, rel string) string {
	if category == "" || strings.Contains(category, "/") {
		return category
	}
	first, _, nested := strings.Cut(filepath.ToSlash(rel), "/")
	if !nested {
		return category
	}
	return catPath(category, first)
}

func projectSubcategories(category string, folders []string) []string {
	if category == "" || strings.Contains(category, "/") {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, folder := range folders {
		first, _, _ := strings.Cut(folder, "/")
		if first == "" {
			continue
		}
		name := catPath(category, first)
		if !seen[name] {
			out = append(out, name)
			seen[name] = true
		}
	}
	return out
}
