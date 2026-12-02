package server

import (
	"io"
	"net/http"
	"strings"

	"github.com/hyskr/easyread/backend/importer"
)

func translationState(paper, job Object) string {
	state := text(job["state"])
	if state == "queued" || state == "running" || state == "confirm" {
		if text(job["type"]) == "translate" {
			return "active"
		}
		return "busy"
	}
	pages := array(object(paper["meta"])["pages"])
	tr := object(paper["translation"])
	en := map[int]bool{}
	for _, v := range array(tr["en_pages"]) {
		en[integer(v)] = true
	}
	translated := map[int]bool{}
	for _, v := range array(tr["done_pages"]) {
		n := integer(v)
		if !en[n] {
			translated[n] = true
		}
	}
	if len(pages) > 0 {
		complete := true
		for _, v := range pages {
			if !translated[integer(object(v)["n"])] {
				complete = false
				break
			}
		}
		if complete {
			return "complete"
		}
	}
	return "queued"
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func (a *App) importCitation(w http.ResponseWriter, r *http.Request) error {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/p/"), "/")
	source, err := a.Library.Workspace(parts[0])
	if err != nil {
		return err
	}
	var data []byte
	var name, refID, fingerprint string
	var meta Object
	translateAfter := false
	if parts[1] == "citation-import-pdf" {
		r.Body = http.MaxBytesReader(w, r.Body, MaxUpload)
		data, err = io.ReadAll(r.Body)
		name = r.URL.Query().Get("name")
		if name == "" {
			name = "paper.pdf"
		}
		translateAfter = r.URL.Query().Get("translate") == "1"
		refID = r.URL.Query().Get("ref_id")
		fingerprint = r.URL.Query().Get("fingerprint")
	} else {
		var b Object
		b, err = body(w, r)
		if err != nil {
			return err
		}
		translateAfter = b["translate"] == true
		refID = text(b["ref_id"])
		fingerprint = text(b["fingerprint"])
		if ref := text(b["ref"]); ref != "" || text(b["citation_text"]) == "" {
			data, name, meta, err = importer.Fetch(r.Context(), ref)
		} else {
			data, name, meta, err = importer.FetchCitedText(r.Context(), clipRunes(text(b["citation_text"]), 2000))
		}
	}
	if err != nil {
		return err
	}
	ws, fresh, err := a.Library.ImportPDF(data, name, meta)
	if err != nil {
		return err
	}
	result := Object{"id": ws.ID(), "new": fresh}
	if err = a.Library.LinkReference(source, refID, fingerprint, ws.ID()); err != nil {
		result["citation_error"] = err.Error()
	}
	paper, err := ws.Load("paper")
	if err != nil {
		return err
	}
	job, err := ws.Load("job")
	if err != nil {
		return err
	}
	active := text(job["state"]) == "queued" || text(job["state"]) == "running"
	queued := fresh || (len(array(object(paper["meta"])["pages"])) == 0 && !active)
	translation := ""
	if translateAfter {
		translation = translationState(paper, job)
		queued = translation == "queued"
	}
	if queued {
		if translateAfter {
			_, err = a.Jobs.Enqueue(ws, Object{"translate": true})
		} else {
			_, err = a.Jobs.Prepare(ws)
		}
		if err != nil {
			return err
		}
	}
	result["queued"] = queued
	if translation != "" {
		result["translation"] = translation
	}
	response(w, 200, result)
	return nil
}
