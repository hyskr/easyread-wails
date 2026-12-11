package server

import (
	"context"
	"github.com/hyskr/easyread/backend/exporter"
	"github.com/hyskr/easyread/backend/importer"
	"github.com/hyskr/easyread/backend/translate"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHTTPWebImportAndOfflineExport(t *testing.T) {
	a, s := testApp(t)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<html><head><title>Web sample</title></head><body><article><p>` + strings.Repeat("Static article with bold words. ", 15) + `</p></article></body></html>`))
	}))
	defer source.Close()
	code, result := call(t, s, a, "POST", "/api/import-url", Object{"ref": source.URL, "kind": "web", "translate": false}, true)
	if code != 200 {
		t.Fatal(code, result)
	}
	id := text(result["id"])
	resp, err := s.Client().Get(s.URL + "/p/" + id + "/source.html")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "data-easyread-run") {
		t.Fatal(resp.StatusCode, string(body))
	}
	ws, err := a.Library.Workspace(id)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../../easyread/web")
	if err != nil {
		t.Fatal(err)
	}
	output, _, err := exporter.HTML(ws, root, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(output), "web_snapshot") {
		t.Fatal("snapshot missing from offline document")
	}
}

func TestInteractiveWebReimportAndVisibleTranslation(t *testing.T) {
	a, s := testApp(t)
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "<article>"+strings.Repeat("Example article. ", 12)+"</article>")
	}))
	defer source.Close()
	old := importer.HTTPClient
	importer.HTTPClient = source.Client()
	defer func() { importer.HTTPClient = old }()
	body := Object{"ref": source.URL, "kind": "interactive", "translate": false}
	status, res := call(t, s, a, "POST", "/api/import-url", body, true)
	if status != 200 || res["new"] != true {
		t.Fatal(status, res)
	}
	id := text(res["id"])
	ws, err := a.Library.Workspace(id)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		j, err := ws.Load("job")
		if err != nil {
			t.Fatal(err)
		}
		if j["state"] == "done" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(j)
		}
		time.Sleep(10 * time.Millisecond)
	}
	p, err := ws.Load("paper")
	if err != nil || object(p["meta"])["interactive"] != true || len(array(object(p["translation"])["en_pages"])) == 0 {
		t.Fatal(p, err)
	}

	oldRun := translate.Run
	defer func() { translate.Run = oldRun }()
	translate.Run = func(context.Context, Object, string, string, []string) (string, Object, error) {
		return `{"0":"文字"}`, nil, nil
	}
	for _, count := range []float64{1, 0} {
		status, res = call(t, s, a, "POST", "/api/p/"+id+"/translate-visible", Object{"texts": []string{"Text", "Text"}}, true)
		if status != 200 || res["count"] != count {
			t.Fatal(status, res)
		}
	}
	body["translate"], body["scope"], body["pages"], body["page_cap"] = true, "body", "invalid", 1
	status, res = call(t, s, a, "POST", "/api/import-arxiv", body, true)
	if status != 200 || res["id"] != id || res["new"] != false || res["queued"] != true {
		t.Fatal(status, res)
	}
	j, err := ws.Load("job")
	if err != nil || j["scope"] != "all" || j["type"] != "translate" || j["pages"] != nil || j["page_cap"] != nil {
		t.Fatal(j, err)
	}
}
