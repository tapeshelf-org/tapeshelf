package summaries

import "net/http"

// Picture is the picture of one entry for the pages of tapeshelf. The frame gets its pictures in
// another way, because it has no sign-in; see File.
func (h *Handler) Picture(w http.ResponseWriter, r *http.Request) {
	picture, err := h.app.EntryPicture(r.Context(), r.PathValue("id"), r.PathValue("hash"))
	if err != nil {
		h.render.FailFile(w, r, err, false)
		return
	}
	h.render.Picture(w, r, picture)
}
