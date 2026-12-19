package web

import (
	"encoding/json"
	"net/http"
)

// Versions is what GET /api/v1/version reports.
type Versions struct {
	Tapeshelf string
	LTFS      string // empty when LTFS is not installed or did not answer
}

func (v Versions) serve(w http.ResponseWriter, _ *http.Request) {
	body := struct {
		Version     string  `json:"version"`
		LTFSVersion *string `json:"ltfs_version"`
	}{Version: v.Tapeshelf}
	if v.LTFS != "" {
		body.LTFSVersion = &v.LTFS
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(body)
}
