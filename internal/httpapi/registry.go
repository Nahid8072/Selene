package httpapi

import (
	"io"
	"net/http"

	"selene/internal/register"
	"selene/internal/registry"
)

func (h Handler) createDataset(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, register.InvalidRequestBody, id)
		return
	}
	if h.Registry == nil {
		writeAPIError(w, http.StatusInternalServerError, registry.NotPersisted, id)
		return
	}
	row, apiErr := h.Registry.CreateDataset(r.Context(), id, body)
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusCreated, id, row)
}

func (h Handler) listDatasets(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Registry == nil {
		writeAPIError(w, http.StatusInternalServerError, registry.NotPersisted, id)
		return
	}
	page, apiErr := h.Registry.ListDatasets(r.Context(), id, r.URL.Query().Get("page"), r.URL.Query().Get("page_size"))
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, page)
}

func (h Handler) getDataset(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Registry == nil {
		writeAPIError(w, http.StatusInternalServerError, registry.NotPersisted, id)
		return
	}
	row, apiErr := h.Registry.GetDataset(r.Context(), r.PathValue("datasetID"), id)
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, row)
}

func (h Handler) createConfiguration(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, register.InvalidRequestBody, id)
		return
	}
	if h.Registry == nil {
		writeAPIError(w, http.StatusInternalServerError, registry.NotPersisted, id)
		return
	}
	row, apiErr := h.Registry.CreateConfiguration(r.Context(), id, body)
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusCreated, id, row)
}

func (h Handler) listConfigurations(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Registry == nil {
		writeAPIError(w, http.StatusInternalServerError, registry.NotPersisted, id)
		return
	}
	page, apiErr := h.Registry.ListConfigurations(r.Context(), id, r.URL.Query().Get("page"), r.URL.Query().Get("page_size"))
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, page)
}

func (h Handler) getConfiguration(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Registry == nil {
		writeAPIError(w, http.StatusInternalServerError, registry.NotPersisted, id)
		return
	}
	row, apiErr := h.Registry.GetConfiguration(r.Context(), r.PathValue("configurationID"), id)
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, row)
}
