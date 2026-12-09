package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/Catlike14/stackbridge/internal/app"
)

// multipartSlack is room for multipart framing on top of the file itself.
const multipartSlack = 64 << 10

// maxImportBody bounds an imported export. It is larger than maxBody because an
// export at the import list limits (5000 study log entries) can exceed 1 MiB.
const maxImportBody = 8 << 20

func (s *server) apiExportProfile(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	var e app.Export
	if err == nil {
		e, err = s.svc.Export(r.Context(), id)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	raw, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		s.apiFail(w, r, fmt.Errorf("encoding export: %w", err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="stackbridge-profile-`+itoa(id)+`.json"`)
	_, _ = w.Write(append(raw, '\n'))
}

func (s *server) apiImportProfile(w http.ResponseWriter, r *http.Request) {
	var e app.Export
	if err := decodeJSON(http.MaxBytesReader(w, r.Body, maxImportBody), &e); err != nil {
		s.apiFail(w, r, err)
		return
	}
	id, err := s.svc.Import(r.Context(), e)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/profiles/"+itoa(id))
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (s *server) apiDeleteProfile(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	if err == nil {
		err = s.svc.DeleteProfile(r.Context(), id)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// importProfilePage takes an uploaded export file (multipart, at most maxImportBody
// bytes of file) and redirects to the new profile.
func (s *server) importProfilePage(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxImportBody+multipartSlack)
	if err := r.ParseMultipartForm(multipartSlack); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.fail(w, r, err)
			return
		}
		s.fail(w, r, fmt.Errorf("%w: reading upload", errBadRequest))
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, _, err := r.FormFile("file")
	if err != nil {
		s.fail(w, r, fmt.Errorf("%w: choose a file to import", errBadRequest))
		return
	}
	defer file.Close()
	lr := &io.LimitedReader{R: file, N: maxImportBody + 1}
	var e app.Export
	if err := decodeJSON(lr, &e); err != nil {
		if lr.N <= 0 {
			err = &http.MaxBytesError{Limit: maxImportBody}
		} else {
			err = fmt.Errorf("%w: the file is not a StackBridge export", errBadRequest)
		}
		s.fail(w, r, err)
		return
	}
	id, err := s.svc.Import(r.Context(), e)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/profiles/"+itoa(id)+"?notice=Profile+imported", http.StatusSeeOther)
}

// deleteProfilePage deletes a profile and sends the browser to the list.
func (s *server) deleteProfilePage(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	if err == nil {
		err = s.svc.DeleteProfile(r.Context(), id)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if isHX(r) {
		w.Header().Set("HX-Redirect", "/")
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
