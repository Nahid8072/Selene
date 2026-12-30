package httpapi

import (
	"io"
	"net/http"

	"selene/internal/benchmark"
	"selene/internal/register"
)

func (h Handler) createBenchmark(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, register.InvalidRequestBody, id)
		return
	}
	if h.Benchmarks == nil {
		writeAPIError(w, http.StatusInternalServerError, benchmark.NotPersisted, id)
		return
	}
	row, apiErr := h.Benchmarks.Create(r.Context(), id, body)
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusAccepted, id, row)
}

func (h Handler) getBenchmark(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Benchmarks == nil {
		writeAPIError(w, http.StatusInternalServerError, benchmark.NotPersisted, id)
		return
	}
	row, apiErr := h.Benchmarks.Get(r.Context(), r.PathValue("runID"), id)
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, row)
}

func (h Handler) listBenchmarkTrials(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Benchmarks == nil {
		writeAPIError(w, http.StatusInternalServerError, benchmark.NotPersisted, id)
		return
	}
	row, apiErr := h.Benchmarks.Trials(r.Context(), r.PathValue("runID"), id, r.URL.Query().Get("page"), r.URL.Query().Get("page_size"))
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, row)
}

func (h Handler) ingestBenchmarkTrial(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	body, err := io.ReadAll(io.LimitReader(r.Body, 256*1024+1))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, register.InvalidRequestBody, id)
		return
	}
	if h.Benchmarks == nil {
		writeAPIError(w, http.StatusInternalServerError, benchmark.NotPersisted, id)
		return
	}
	row, apiErr := h.Benchmarks.Ingest(r.Context(), r.PathValue("runID"), r.Header.Get("X-Selene-Bench-Token"), body)
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusCreated, id, row)
}
