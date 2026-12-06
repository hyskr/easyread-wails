package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestProjectRulesScanAndMove(t *testing.T) {
	a, s := testApp(t)
	post := func(endpoint string, b Object) Object {
		t.Helper()
		code, res := call(t, s, a, "POST", "/api/library/"+endpoint, b, true)
		if code != 200 {
			t.Fatal(code, res)
		}
		return res
	}
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	file := filepath.Join(dir, "present.pdf")
	if err := os.WriteFile(file, tinyPDF(), 0600); err != nil {
		t.Fatal(err)
	}
	rule := Object{"enabled": true, "category": "Reading", "auto_translate": true}
	post("project-folder", rule)
	projects := func() []any {
		t.Helper()
		_, v := call(t, s, a, "GET", "/api/library", nil, false)
		return array(v["projects"])
	}
	scan := func(expected string) {
		t.Helper()
		rows := projects()
		if len(rows) != 1 || object(object(rows[0])["scan"])["state"] != expected {
			t.Fatal(rows)
		}
	}
	scan("ready")
	rule["path"] = dir
	id := post("project-folder", rule)["id"]
	if len(a.watch.roots["project:category:Reading"].TranslateBaseline) != 1 {
		t.Fatal("missing baseline")
	}
	scan("scanning")
	a.pollFolders()
	a.pollFolders()
	scan("ready")
	p := object(projects()[0])
	papers := array(p["papers"])
	if len(papers) != 1 {
		t.Fatal(p)
	}
	ws, e := a.Library.Workspace(text(papers[0]))
	if e != nil {
		t.Fatal(e)
	}
	j, _ := ws.Load("job")
	if j["translate"] != false {
		t.Fatal(j)
	}
	bad := filepath.Join(dir, "incomplete.pdf")
	if e = os.WriteFile(bad, []byte("%PDF"), 0600); e != nil {
		t.Fatal(e)
	}
	a.pollFolders()
	scan("scanning")
	a.pollFolders()
	scan("error")
	// A stable replacement for the incomplete file is outside the enable-time baseline.
	if err := os.WriteFile(bad, append(tinyPDF(), ' '), 0600); err != nil {
		t.Fatal(err)
	}
	a.pollFolders()
	a.pollFolders()
	scan("ready")
	members := array(object(projects()[0])["papers"])
	if len(members) != 2 {
		t.Fatal(members)
	}
	for _, member := range members {
		if member != ws.ID() {
			added, err := a.Library.Workspace(text(member))
			if err != nil {
				t.Fatal(err)
			}
			job, err := added.Load("job")
			if err != nil || job["type"] != "translate" {
				t.Fatal(job, err)
			}
		}
	}
	post("project-category", Object{"source": "Reading", "target": "Renamed"})
	if row := object(projects()[0]); row["id"] != id || row["category"] != "Renamed" {
		t.Fatal(row)
	}
	post("project-folder", Object{"category": "Other", "enabled": true, "auto_translate": true})
	code, _ := call(t, s, a, "POST", "/api/library/project-category", Object{"source": "Renamed", "target": "Other"}, true)
	if code == 200 {
		t.Fatal("rename collision accepted")
	}
	for _, name := range []string{"Other", "Renamed"} {
		post("project-category", Object{"source": name, "target": nil})
	}
	if len(projects()) != 0 {
		t.Fatal(projects())
	}
}

func TestJoiningProjectQueuesExistingPaper(t *testing.T) {
	for _, route := range []string{"item", "similar/file", "import", "import-read", "import-prepare", "babeldoc"} {
		t.Run(route, func(t *testing.T) {
			a, s := testApp(t)
			ws := fixture(t, a)
			_, err := a.Config.Save(Object{"engine": "openai", "openai": Object{"base_url": "http://127.0.0.1:1", "model": "test"}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = a.configureProjectFolder("", true, nil, true, "Reading"); err != nil {
				t.Fatal(err)
			}
			var code int
			var res Object
			switch route {
			case "item":
				code, res = call(t, s, a, "POST", "/api/p/"+ws.ID()+"/item", Object{"tags": []string{"Reading"}}, true)
			case "similar/file":
				a.similar.mu.Lock()
				_, err = a.similar.saveLocked(Object{"id": "task-test", "focus": ws.ID(), "state": "ready", "matches": []any{}}, nil)
				a.similar.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				code, res = call(t, s, a, "POST", "/api/library/similar/file", Object{"id": "task-test", "papers": []any{}, "folder": "Reading"}, true)
			default:
				query := map[string]string{"import-read": "&read=1", "import-prepare": "&translate=0", "babeldoc": "&babeldoc=1"}[route]
				req, _ := http.NewRequest("POST", s.URL+"/api/import?category=Reading"+query, bytes.NewBufferString("%PDFfixture"))
				req.Header.Set("X-Token", a.Token)
				resp, e := s.Client().Do(req)
				if e != nil {
					t.Fatal(e)
				}
				defer resp.Body.Close()
				code = resp.StatusCode
				if err = json.NewDecoder(resp.Body).Decode(&res); err != nil {
					t.Fatal(err)
				}
				if res["queued"] != (route == "import") {
					t.Fatal(res)
				}
			}
			if code != 200 {
				t.Fatal(code, res)
			}
			job, _ := ws.Load("job")
			want := route == "item" || route == "similar/file" || route == "import"
			if (job["type"] == "translate") != want {
				t.Fatal(job)
			}
			item, _ := ws.Load("item")
			if (len(array(item["tags"])) > 0) != (route != "babeldoc") {
				t.Fatal(item)
			}
		})
	}
}
