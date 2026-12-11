package server

import (
	"github.com/hyskr/easyread/backend/importer"
	"net/http"
)

func (a *App) importWeb(w http.ResponseWriter, r *http.Request, b Object) error {
	snapshot, meta, blocks, err := importer.FetchWebWithOptions(r.Context(), text(b["ref"]), b["kind"] == "interactive")
	if err != nil {
		return err
	}
	ws, fresh, err := a.Library.ImportWeb(text(b["ref"]), snapshot, meta, blocks)
	if err != nil {
		return err
	}
	return a.importResult(w, ws, fresh, b)
}
