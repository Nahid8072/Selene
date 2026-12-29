package httpapi

import (
	"net/http"

	"selene/internal/refresh"
	"selene/internal/register"
)

func (h Handler) listRepositories(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Register == nil {
		writeAPIError(w, http.StatusInternalServerError, register.NotPersisted, id)
		return
	}
	page, apiErr := h.Register.List(r.Context(), id, r.URL.Query().Get("page"), r.URL.Query().Get("page_size"))
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, page)
}

func (h Handler) getRepository(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Register == nil {
		writeAPIError(w, http.StatusInternalServerError, register.NotPersisted, id)
		return
	}
	body, apiErr := h.Register.Get(r.Context(), r.PathValue("repositoryID"), id)
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, body)
}

func (h Handler) getRepositoryCache(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Sync == nil {
		writeAPIError(w, http.StatusInternalServerError, refresh.NotPersisted, id)
		return
	}
	body, apiErr := h.Sync.GetCache(r.Context(), r.PathValue("repositoryID"), id)
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, body)
}

func (h Handler) listRepositoryRefs(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Sync == nil {
		writeAPIError(w, http.StatusInternalServerError, refresh.NotPersisted, id)
		return
	}
	page, apiErr := h.Sync.ListRefs(r.Context(), r.PathValue("repositoryID"), id, r.URL.Query().Get("page"), r.URL.Query().Get("page_size"))
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, page)
}

func (h Handler) listRepositoryCommits(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Sync == nil {
		writeAPIError(w, http.StatusInternalServerError, refresh.NotPersisted, id)
		return
	}
	page, apiErr := h.Sync.ListCommits(r.Context(), r.PathValue("repositoryID"), id, r.URL.Query().Get("page"), r.URL.Query().Get("page_size"))
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, page)
}

func (h Handler) getCache(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Sync == nil {
		writeAPIError(w, http.StatusInternalServerError, refresh.NotPersisted, id)
		return
	}
	body, apiErr := h.Sync.Rollup(r.Context(), id)
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, body)
}
