package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/hyskr/easyread/backend/chat"
	"github.com/hyskr/easyread/backend/config"
	"github.com/hyskr/easyread/backend/engines"
	"github.com/hyskr/easyread/backend/store"
)

var similarIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{4,64}$`)

type similarTasks struct {
	joined  func(*store.Workspace, []string) (bool, error)
	lib     *store.Library
	cfgMgr  *config.Manager
	folder  string
	mu      sync.Mutex
	cond    *sync.Cond
	tasks   map[string]Object
	cancels map[string]context.CancelFunc
	queue   []string
	closed  bool
	wg      sync.WaitGroup
}

func newSimilarTasks(lib *store.Library, cfgMgr *config.Manager, joined func(*store.Workspace, []string) (bool, error)) *similarTasks {
	s := &similarTasks{joined: joined,
		lib:     lib,
		cfgMgr:  cfgMgr,
		folder:  filepath.Join(lib.Root, ".similar-papers"),
		tasks:   map[string]Object{},
		cancels: map[string]context.CancelFunc{},
	}
	s.cond = sync.NewCond(&s.mu)
	paths, _ := filepath.Glob(filepath.Join(s.folder, "*.json"))
	for _, path := range paths {
		task, err := store.ReadJSON(path)
		stem := strings.TrimSuffix(filepath.Base(path), ".json")
		if err != nil || task == nil || text(task["id"]) != stem ||
			task["focus"] == nil || task["state"] == nil || task["matches"] == nil || task["note"] == nil || task["at"] == nil {
			continue
		}
		if text(task["state"]) == "queued" || text(task["state"]) == "running" {
			task["state"] = "error"
			task["error"] = "查找已中断，可以继续"
		}
		s.tasks[stem] = task
	}
	s.wg.Add(1)
	go s.workerLoop()
	return s
}

func (s *similarTasks) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	for _, cancel := range s.cancels {
		cancel()
	}
	s.cond.Broadcast()
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *similarTasks) Busy() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, task := range s.tasks {
		st := text(task["state"])
		if st == "running" || st == "queued" {
			return true
		}
	}
	return false
}

func cloneObject(v Object) Object {
	if v == nil {
		return Object{}
	}
	b, _ := json.Marshal(v)
	var out Object
	_ = json.Unmarshal(b, &out)
	if out == nil {
		return Object{}
	}
	return out
}

func (s *similarTasks) saveLocked(task Object, changes Object) (Object, error) {
	record := cloneObject(task)
	for k, v := range changes {
		record[k] = v
	}
	if err := os.MkdirAll(s.folder, 0755); err != nil {
		return nil, err
	}
	if err := store.WriteJSON(filepath.Join(s.folder, text(record["id"])+".json"), record); err != nil {
		return nil, err
	}
	s.tasks[text(record["id"])] = record
	return record, nil
}

func (s *similarTasks) Listing() []Object {
	if s == nil {
		return []Object{}
	}
	s.mu.Lock()
	rows := make([]Object, 0, len(s.tasks))
	for _, task := range s.tasks {
		if text(task["state"]) == "filed" {
			continue
		}
		row := Object{}
		for k, v := range task {
			if k == "scan" || k == "folders" {
				continue
			}
			row[k] = v
		}
		rows = append(rows, row)
	}
	s.mu.Unlock()
	sort.SliceStable(rows, func(i, j int) bool {
		return text(rows[i]["at"]) > text(rows[j]["at"])
	})
	return rows
}

func folderChoices(body Object) []string {
	raw, ok := body["folders"].([]any)
	if !ok {
		return []string{}
	}
	seen := map[string]bool{}
	out := []string{}
	for _, v := range raw {
		name := chat.CategoryName(v)
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
			if len(out) >= 100 {
				break
			}
		}
	}
	return out
}

func randomHex16() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *similarTasks) responseLang() string {
	prefs, _ := s.cfgMgr.Prefs()
	if lang := text(object(prefs["ui"])["lang"]); lang != "" && lang != "auto" {
		return lang
	}
	if env := os.Getenv("EASYREAD_LANG"); env != "" {
		return env
	}
	return "zh"
}

func (s *similarTasks) Start(body Object) (Object, error) {
	focus, fok := body["focus"].(string)
	noteRaw, hasNote := body["note"]
	note := ""
	if hasNote && noteRaw != nil {
		var nok bool
		note, nok = noteRaw.(string)
		if !nok {
			return nil, errors.New("论文选择无效")
		}
	}
	if !fok || focus == "" || len([]rune(note)) > 2000 {
		return nil, errors.New("论文选择无效")
	}
	ws, err := s.lib.Workspace(focus)
	if err != nil || ws == nil {
		return nil, errors.New("这篇论文已不在 AI 目录中")
	}
	item, err := ws.Load("item")
	if err != nil || item["ai_indexed"] == false {
		return nil, errors.New("这篇论文已不在 AI 目录中")
	}
	note = strings.TrimSpace(note)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("server shutting down")
	}
	for _, task := range s.tasks {
		st := text(task["state"])
		if text(task["focus"]) == focus && text(task["note"]) == note && (st == "queued" || st == "running") {
			return Object{"id": task["id"]}, nil
		}
	}
	var base Object
	if retryRaw, hasRetry := body["retry"]; hasRetry && retryRaw != nil && retryRaw != "" {
		retryID, rok := retryRaw.(string)
		if !rok {
			return nil, errors.New("论文选择无效")
		}
		existing := s.tasks[retryID]
		if existing == nil || text(existing["focus"]) != focus || text(existing["note"]) != note || text(existing["state"]) != "error" {
			return nil, errors.New("这条建议已处理，请刷新")
		}
		base = existing
	} else {
		folders := folderChoices(body)
		anyFolders := make([]any, len(folders))
		for i, f := range folders {
			anyFolders[i] = f
		}
		base = Object{
			"id":      randomHex16(),
			"focus":   focus,
			"note":    note,
			"at":      store.Now(),
			"done":    0,
			"matches": []any{},
			"scan":    nil,
			"folders": anyFolders,
		}
	}
	task, err := s.saveLocked(base, Object{"state": "queued", "error": ""})
	if err != nil {
		return nil, err
	}
	tid := text(task["id"])
	s.queue = append(s.queue, tid)
	s.cond.Signal()
	return Object{"id": tid}, nil
}

func (s *similarTasks) Delete(body Object) (Object, error) {
	key, ok := body["id"].(string)
	if !ok || !similarIDRE.MatchString(key) {
		return nil, errors.New("论文选择无效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks[key] != nil {
		if cancel, exists := s.cancels[key]; exists {
			cancel()
			delete(s.cancels, key)
		}
		err := os.Remove(filepath.Join(s.folder, key+".json"))
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		delete(s.tasks, key)
	}
	return Object{"ok": true}, nil
}

func (s *similarTasks) workerLoop() {
	defer s.wg.Done()
	for {
		s.mu.Lock()
		for !s.closed && len(s.queue) == 0 {
			s.cond.Wait()
		}
		if s.closed {
			s.mu.Unlock()
			return
		}
		tid := s.queue[0]
		s.queue = s.queue[1:]
		task := s.tasks[tid]
		if task == nil || text(task["state"]) != "queued" {
			s.mu.Unlock()
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		s.cancels[tid] = cancel
		s.mu.Unlock()

		s.runTask(ctx, tid)

		cancel()
		s.mu.Lock()
		if s.cancels[tid] != nil {
			delete(s.cancels, tid)
		}
		s.mu.Unlock()
	}
}

func stringSlice(v any) []string {
	out := []string{}
	for _, raw := range array(v) {
		if s, ok := raw.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func anySlice(v []string) []any {
	out := make([]any, len(v))
	for i, s := range v {
		out[i] = s
	}
	return out
}

func (s *similarTasks) runTask(ctx context.Context, tid string) {
	checkpoint := func(changes Object) (Object, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		current := s.tasks[tid]
		if current == nil {
			return nil, context.Canceled
		}
		return s.saveLocked(current, changes)
	}

	s.mu.Lock()
	task := cloneObject(s.tasks[tid])
	s.mu.Unlock()
	if len(task) == 0 || ctx.Err() != nil {
		return
	}
	focus := text(task["focus"])
	scan := stringSlice(task["scan"])
	if task["scan"] == nil {
		all, err := s.lib.All()
		if err != nil {
			_, _ = checkpoint(Object{"state": "error", "error": err.Error()})
			return
		}
		scan = []string{}
		for _, ws := range all {
			if ws.ID() != focus {
				scan = append(scan, ws.ID())
			}
		}
	}
	task, err := checkpoint(Object{"state": "running", "scan": anySlice(scan), "total": len(scan)})
	if err != nil {
		return
	}
	cfg, err := s.cfgMgr.Load()
	if err != nil {
		_, _ = checkpoint(Object{"state": "error", "error": err.Error()})
		return
	}
	ec, _, err := engines.EngineConfig(cfg, "")
	if err != nil {
		_, _ = checkpoint(Object{"state": "error", "error": err.Error()})
		return
	}
	lang := s.responseLang()
	folders := stringSlice(task["folders"])
	done := integer(task["done"])
	limit := len(scan)
	if limit < 1 {
		limit = 1
	}
	for offset := done; offset < limit; offset += 24 {
		if ctx.Err() != nil {
			return
		}
		seed := chat.CatalogCard(s.lib, focus)
		if seed == nil {
			_, _ = checkpoint(Object{"state": "error", "error": "这篇论文已不在 AI 目录中"})
			return
		}
		end := offset + 24
		if end > len(scan) {
			end = len(scan)
		}
		batch := scan[offset:end]
		cards := map[string]chat.M{}
		for _, pid := range batch {
			if card := chat.CatalogCard(s.lib, pid); card != nil {
				cards[pid] = card
			}
		}
		if ctx.Err() != nil {
			return
		}
		suggested := text(task["suggested_folder"])
		var matches []string
		var name string
		if len(cards) > 0 || suggested == "" {
			matches, name, err = chat.FindSimilarMatches(ctx, ec, seed, text(task["note"]), cards, folders, suggested == "", lang)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				msg := err.Error()
				if r := []rune(msg); len(r) > 500 {
					msg = string(r[:500])
				}
				_, _ = checkpoint(Object{"state": "error", "error": msg})
				return
			}
		}
		if suggested == "" {
			suggested = name
		}
		combined := append(stringSlice(task["matches"]), matches...)
		task, err = checkpoint(Object{
			"done":             offset + len(batch),
			"matches":          anySlice(combined),
			"suggested_folder": suggested,
		})
		if err != nil {
			return
		}
	}
	_, _ = checkpoint(Object{"state": "ready", "scan": nil})
}

func (s *similarTasks) Recommend(ctx context.Context, body Object) (Object, error) {
	key, ok := body["id"].(string)
	if !ok || !similarIDRE.MatchString(key) {
		return nil, errors.New("论文选择无效")
	}
	s.mu.Lock()
	task := cloneObject(s.tasks[key])
	s.mu.Unlock()
	if len(task) == 0 || text(task["state"]) != "ready" {
		return nil, errors.New("这条建议已处理，请刷新")
	}
	if suggested := text(task["suggested_folder"]); suggested != "" {
		return Object{"folder": suggested}, nil
	}
	focus := text(task["focus"])
	seed := chat.CatalogCard(s.lib, focus)
	if seed == nil {
		return nil, errors.New("这篇论文已不在 AI 目录中")
	}
	matches := stringSlice(task["matches"])
	if len(matches) > 12 {
		matches = matches[:12]
	}
	cards := map[string]chat.M{}
	for _, pid := range matches {
		if card := chat.CatalogCard(s.lib, pid); card != nil {
			cards[pid] = card
		}
	}
	cfg, err := s.cfgMgr.Load()
	if err != nil {
		return nil, err
	}
	ec, _, err := engines.EngineConfig(cfg, "")
	if err != nil {
		return nil, err
	}
	_, name, err := chat.FindSimilarMatches(ctx, ec, seed, text(task["note"]), cards, folderChoices(body), true, s.responseLang())
	if err != nil {
		return nil, err
	}
	if name == "" {
		return nil, errors.New("模型没有返回可用的分类建议")
	}
	s.mu.Lock()
	latest := s.tasks[key]
	if latest != nil && text(latest["state"]) == "ready" {
		_, _ = s.saveLocked(latest, Object{"suggested_folder": name})
	}
	s.mu.Unlock()
	return Object{"folder": name}, nil
}

func (s *similarTasks) File(body Object) (Object, error) {
	key, ok := body["id"].(string)
	name := chat.CategoryName(body["folder"])
	rawPicked, pok := body["papers"].([]any)
	if !ok || !similarIDRE.MatchString(key) || name == "" || !pok {
		return nil, errors.New("分类名称无效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	task := s.tasks[key]
	state := text(task["state"])
	if task == nil || (state != "ready" && state != "filing" && state != "filed") {
		return nil, errors.New("这条建议已处理，请刷新")
	}
	allowed := map[string]bool{}
	for _, pid := range stringSlice(task["matches"]) {
		allowed[pid] = true
	}
	picked := make([]string, 0, len(rawPicked))
	for _, v := range rawPicked {
		pid, ok := v.(string)
		if !ok || !allowed[pid] {
			return nil, errors.New("论文选择无效")
		}
		picked = append(picked, pid)
	}
	seen := map[string]bool{}
	members := []string{}
	for _, pid := range append([]string{text(task["focus"])}, picked...) {
		if pid != "" && !seen[pid] {
			seen[pid] = true
			members = append(members, pid)
		}
	}
	if state == "ready" {
		updated, err := s.saveLocked(task, Object{"state": "filing", "folder": name, "members": anySlice(members)})
		if err != nil {
			return nil, err
		}
		task = updated
	} else {
		existingMembers := stringSlice(task["members"])
		same := text(task["folder"]) == name && len(existingMembers) == len(members)
		for i := 0; same && i < len(members); i++ {
			if existingMembers[i] != members[i] {
				same = false
			}
		}
		if !same {
			return nil, errors.New("这条建议已处理，请刷新")
		}
	}
	if text(task["state"]) == "filed" {
		return Object{"ok": true}, nil
	}
	for _, pid := range members {
		if ws, err := s.lib.Workspace(pid); err == nil && ws != nil {
			_, added, err := ws.PatchItemCategories(Object{"add_category": name})
			if err == nil && len(added) > 0 {
				_, err = s.joined(ws, added)
			}
			if err != nil {
				return nil, err
			}
		}
	}
	if _, err := s.saveLocked(task, Object{"state": "filed"}); err != nil {
		return nil, err
	}
	return Object{"ok": true}, nil
}
