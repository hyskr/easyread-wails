package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hyskr/easyread/backend/store"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type watchOptions struct {
	Subcategories     []string           `json:"subcategories,omitempty"`
	Workspace         string             `json:"workspace,omitempty"`
	Category          string             `json:"category,omitempty"`
	AutoTranslate     bool               `json:"auto_translate,omitempty"`
	TranslateBaseline map[string][]int64 `json:"translate_baseline,omitempty"`
	Project           string             `json:"project,omitempty"`
	Path              string             `json:"path"`
	Link              bool               `json:"link"`
	KeepFilename      bool               `json:"keep_filename"`
	Done              map[string][]int64 `json:"done"`
	Members           map[string]string  `json:"members,omitempty"`
}
type folderWatch struct {
	// changeMu serializes configuration changes with file imports. Listings only acquire mu.
	changeMu     sync.Mutex
	scanMu       sync.Mutex
	projectScans map[string]Object
	mu           sync.Mutex
	path         string
	roots        map[string]*watchOptions
	previous     map[string]map[string][]int64
}

func (a *App) startFolderWatch() error {
	w := &a.watch
	w.path = filepath.Join(a.Config.Home, "folder-watch", fmt.Sprintf("%x.json", sha256.Sum256([]byte(a.Library.Root))))
	w.roots = map[string]*watchOptions{}
	w.projectScans = map[string]Object{}
	w.previous = map[string]map[string][]int64{}
	b, err := os.ReadFile(w.path)
	if err == nil {
		if err = json.Unmarshal(b, &w.roots); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	a.prepareWG.Add(1)
	go func() {
		defer a.prepareWG.Done()
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-a.background.Done():
				return
			case <-ticker.C:
				a.pollFolders()
			}
		}
	}()
	return nil
}
func (w *folderWatch) options(path string) any {
	root, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if opt := w.roots[root]; opt != nil {
		return Object{"link": opt.Link, "keep_filename": opt.KeepFilename}
	}
	return nil
}
func (a *App) configureWatch(b Object) error {
	path := text(b["path"])
	if !filepath.IsAbs(path) {
		return fmt.Errorf("请选择绝对目录路径")
	}
	enabled, ok := b["enabled"].(bool)
	if !ok {
		return fmt.Errorf("enabled must be boolean")
	}
	path = filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	} else if enabled {
		return err
	}
	w := &a.watch
	w.changeMu.Lock()
	defer w.changeMu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	roots := map[string]*watchOptions{}
	for key, opts := range w.roots {
		roots[key] = opts
	}
	if enabled {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("请选择文件夹")
		}
		overlaps := func(other string) bool { return within(other, path) || within(path, other) }
		if overlaps(a.Library.Root) {
			return fmt.Errorf("自动导入目录不能与文献库重叠")
		}
		for key, opts := range roots {
			if strings.HasPrefix(key, "project:") {
				continue
			}
			other := key
			if opts != nil && opts.Path != "" {
				other = opts.Path
			}
			if key != path && overlaps(other) {
				return fmt.Errorf("自动导入目录不能互相包含")
			}
		}
		done := map[string][]int64{}
		if old := roots[path]; old != nil {
			done = old.Done
		}
		roots[path] = &watchOptions{Path: path, Link: b["link"] == true, KeepFilename: b["keep_filename"] == true, Done: done}
	} else {
		delete(roots, path)
	}
	if err := w.save(roots); err != nil {
		return err
	}
	delete(w.previous, path)
	return nil
}
func (a *App) pollFolders() {
	w := &a.watch
	w.scanMu.Lock()
	defer w.scanMu.Unlock()
	a.mu.Lock()
	if a.status != "idle" {
		a.mu.Unlock()
		return
	}
	a.active++
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.active--; a.mu.Unlock() }()
	w.mu.Lock()
	roots := maps.Clone(w.roots)
	w.mu.Unlock()
	for key, entry := range roots {
		if a.background.Err() != nil {
			return
		}
		if entry != nil && entry.Path != "" {
			if err := a.scanFolder(key, entry); err != nil {
				log.Printf("automatic folder import: %v", err)
			}
		}
	}
}
func sameStamp(a, b []int64) bool { return len(a) >= 2 && len(b) >= 2 && a[0] == b[0] && a[1] == b[1] }
func watchRoot(root string) error {
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	if real != root {
		return errors.New("watched path now resolves elsewhere")
	}
	return nil
}

func firstLevelDirs(root string) ([]string, error) {
	if err := watchRoot(root); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		info, err := os.Lstat(filepath.Join(root, entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			dirs = append(dirs, entry.Name())
		}
	}
	return dirs, nil
}

func (a *App) walkFolder(root string) ([]string, map[string][]int64, error) {
	if err := watchRoot(root); err != nil {
		return nil, nil, err
	}
	var folders []string
	found := map[string][]int64{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if a.background.Err() != nil {
			return a.background.Err()
		}
		if path == root && !d.IsDir() {
			return errors.New("请选择文件夹")
		}
		if path != root && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if path != root && d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			folders = append(folders, filepath.ToSlash(rel))
		}
		if !d.Type().IsRegular() || !strings.EqualFold(filepath.Ext(path), ".pdf") {
			return nil
		}
		if len(found) >= 5000 {
			return errors.New("自动导入目录超过 5000 个 PDF")
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		found[filepath.ToSlash(rel)] = []int64{info.Size(), info.ModTime().UnixNano()}
		return nil
	})
	return folders, found, err
}

func (a *App) scanFolder(key string, opt *watchOptions) error {
	if opt == nil || opt.Path == "" {
		return nil
	}
	w := &a.watch
	folders, found, err := a.walkFolder(opt.Path)
	w.mu.Lock()
	if w.roots[key] != opt {
		w.mu.Unlock()
		return nil
	}
	if err != nil {
		if opt.Project != "" {
			w.projectScans[key] = Object{"state": "error", "message": err.Error()}
		}
		w.mu.Unlock()
		return err
	}
	previous := w.previous[key]
	w.previous[key] = found
	w.mu.Unlock()
	updated := *opt
	if opt.Project != "" {
		updated.Subcategories = projectSubcategories(opt.Category, folders)
	}
	updated.Done = map[string][]int64{}
	updated.Members = map[string]string{}
	updated.TranslateBaseline = map[string][]int64{}
	scan := Object{"state": "ready"}
	for rel, stamp := range found {
		if old := opt.TranslateBaseline[rel]; old != nil {
			updated.TranslateBaseline[rel] = old
		}
		if pid := opt.Members[rel]; pid != "" {
			updated.Members[rel] = pid
		}
		if sameStamp(opt.Done[rel], stamp) {
			updated.Done[rel] = stamp
			continue
		}
		if !sameStamp(previous[rel], stamp) {
			if scan["state"] != "error" {
				scan["state"] = "scanning"
			}
			continue
		}
		path := filepath.Join(opt.Path, filepath.FromSlash(rel))
		data, readErr := readWatchFile(path, stamp)
		w.changeMu.Lock()
		if w.roots[key] != opt || a.background.Err() != nil {
			w.changeMu.Unlock()
			return nil
		}
		var pid string
		var settled bool
		if readErr == nil {
			pid, settled, readErr = a.importWatchedFile(opt, rel, path, data, opt.AutoTranslate && !sameStamp(opt.TranslateBaseline[rel], stamp))
		}
		w.changeMu.Unlock()
		if pid != "" && opt.Project != "" {
			updated.Members[rel] = pid
		}
		if readErr != nil {
			if scan["state"] != "error" {
				scan = Object{"state": "error", "message": rel + " — " + readErr.Error()}
			}
			continue
		}
		if settled {
			updated.Done[rel] = stamp
		} else if scan["state"] != "error" {
			scan["state"] = "scanning"
		}
	}
	w.changeMu.Lock()
	defer w.changeMu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.roots[key] != opt {
		return nil
	}
	if opt.Project != "" {
		w.projectScans[key] = scan
	}
	if !slices.Equal(opt.Subcategories, updated.Subcategories) || !maps.Equal(opt.Members, updated.Members) || !maps.EqualFunc(opt.Done, updated.Done, sameStamp) || !maps.EqualFunc(opt.TranslateBaseline, updated.TranslateBaseline, sameStamp) {
		roots := maps.Clone(w.roots)
		roots[key] = &updated
		return w.save(roots)
	}
	return nil
}

func readWatchFile(path string, stamp []int64) ([]byte, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	if real != path {
		return nil, errors.New("watched path now resolves elsewhere")
	}
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || before.Size() != stamp[0] || before.ModTime().UnixNano() != stamp[1] {
		return nil, errors.New("PDF changed during scan")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	after, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(before, after) || after.ModTime() != before.ModTime() || int64(len(data)) != stamp[0] || !bytes.HasPrefix(data, []byte("%PDF")) || !bytes.Contains(data[max(0, len(data)-65536):], []byte("%%EOF")) {
		return nil, errors.New("incomplete or changed PDF")
	}
	return data, nil
}
func (a *App) importWatchedFile(opt *watchOptions, rel, path string, data []byte, translate bool) (string, bool, error) {
	var ws *store.Workspace
	var err error
	if opt.Link {
		ws, _, err = a.Library.ImportPath(path, nil, true, opt.KeepFilename)
	} else {
		ws, _, err = a.Library.ImportPDF(data, filepath.Base(path), nil, opt.KeepFilename)
	}
	if err != nil {
		return "", false, err
	}
	cat := projectCategory(opt.Category, rel)
	if opt.Project == "" {
		cat = filepath.ToSlash(filepath.Join(filepath.Base(opt.Path), filepath.Dir(rel)))
	}
	if cat != "" {
		if _, err = ws.PatchItem(Object{"add_category": cat}); err != nil {
			return "", false, err
		}
	}
	p, err := ws.Load("paper")
	if err != nil {
		return "", false, err
	}
	j, err := ws.Load("job")
	if err != nil {
		return "", false, err
	}
	if translate {
		switch translationState(p, j) {
		case "busy":
			return ws.ID(), j["state"] == "confirm", nil
		case "queued":
			_, err = a.Jobs.Enqueue(ws, Object{"translate": true})
		}
	} else if len(array(object(p["meta"])["pages"])) == 0 && j["state"] != "queued" && j["state"] != "running" && j["state"] != "confirm" {
		_, err = a.Jobs.Prepare(ws)
	}
	return ws.ID(), err == nil, err
}
