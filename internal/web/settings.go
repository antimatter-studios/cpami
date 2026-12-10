package web

import (
	"encoding/json"
	"io"
	"net/http"

	"cpami/internal/accounts"
)

// /api/settings is the allowlisted settings: each is its own field on the
// gateway, read and written one at a time. It is not a config editor.
//
//	GET   /api/settings                    -> {"settings":[{key,kind,value},…]}
//	PATCH /api/settings {"key","value"}    -> the setting, after the write
func (w *Web) settings(rw http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		list, err := w.reg.Settings(r.Context())
		if err != nil {
			writeJSON(rw, http.StatusBadGateway, map[string]string{"error": safeText(err)})
			return
		}
		writeJSON(rw, http.StatusOK, map[string]any{"settings": list})
	case http.MethodPatch:
		var body struct {
			Key   string          `json:"key"`
			Value json.RawMessage `json:"value"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil || body.Key == "" || len(body.Value) == 0 {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "a key and a value are required"})
			return
		}
		out, err := w.reg.SetSetting(r.Context(), body.Key, body.Value)
		if err != nil {
			status := http.StatusBadGateway
			if !accounts.ValidSettingValue(body.Key, body.Value) {
				status = http.StatusBadRequest
			}
			writeJSON(rw, status, map[string]string{"error": safeText(err)})
			return
		}
		writeJSON(rw, http.StatusOK, out)
	default:
		methodNotAllowed(rw, "GET, HEAD, PATCH")
	}
}
