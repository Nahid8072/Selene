package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"selene/internal/benchmark"
	"selene/internal/refresh"
	"selene/internal/register"
	"selene/internal/registry"
	"selene/internal/workspace"
)

// ReadyFunc reports whether PostgreSQL is reachable and at the expected schema.
// A non-nil error is not written to the client.
type ReadyFunc func(context.Context) error

// Handler serves process liveness, database readiness, the read-only security
// document, and repository registration.
type Handler struct {
	Ready      ReadyFunc
	Now        func() time.Time
	Register   *register.Service
	Sync       *refresh.Service
	Workspaces *workspace.Service
	Registry   *registry.Service
	Benchmarks *benchmark.Service
}

func (h Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", h.healthz)
	mux.HandleFunc("GET /readyz", h.readyz)
	mux.HandleFunc("GET /api/v1/security", h.security)
	mux.HandleFunc("POST /api/v1/repositories", h.createRepository)
	mux.HandleFunc("GET /api/v1/repositories", h.listRepositories)
	mux.HandleFunc("GET /api/v1/repositories/{repositoryID}", h.getRepository)
	mux.HandleFunc("GET /api/v1/repositories/{repositoryID}/cache", h.getRepositoryCache)
	mux.HandleFunc("GET /api/v1/repositories/{repositoryID}/refs", h.listRepositoryRefs)
	mux.HandleFunc("GET /api/v1/repositories/{repositoryID}/commits", h.listRepositoryCommits)
	mux.HandleFunc("POST /api/v1/repositories/{repositoryID}/sync", h.syncRepository)
	mux.HandleFunc("GET /api/v1/cache", h.getCache)
	mux.HandleFunc("POST /api/v1/workspaces", h.createWorkspace)
	mux.HandleFunc("GET /api/v1/workspaces", h.listWorkspaces)
	mux.HandleFunc("GET /api/v1/workspaces/{workspaceID}", h.getWorkspace)
	mux.HandleFunc("DELETE /api/v1/workspaces/{workspaceID}", h.destroyWorkspace)
	mux.HandleFunc("GET /api/v1/operations/{operationID}", h.getOperation)
	mux.HandleFunc("POST /api/v1/datasets", h.createDataset)
	mux.HandleFunc("GET /api/v1/datasets", h.listDatasets)
	mux.HandleFunc("GET /api/v1/datasets/{datasetID}", h.getDataset)
	mux.HandleFunc("POST /api/v1/benchmark-configurations", h.createConfiguration)
	mux.HandleFunc("GET /api/v1/benchmark-configurations", h.listConfigurations)
	mux.HandleFunc("GET /api/v1/benchmark-configurations/{configurationID}", h.getConfiguration)
	mux.HandleFunc("POST /api/v1/benchmarks", h.createBenchmark)
	mux.HandleFunc("GET /api/v1/benchmarks/{runID}", h.getBenchmark)
	mux.HandleFunc("GET /api/v1/benchmarks/{runID}/trials", h.listBenchmarkTrials)
	mux.HandleFunc("POST /api/v1/benchmarks/{runID}/trials", h.ingestBenchmarkTrial)
	return mux
}

func (h Handler) createRepository(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, register.InvalidRequestBody, id)
		return
	}
	if h.Register == nil {
		writeAPIError(w, http.StatusInternalServerError, register.NotPersisted, id)
		return
	}
	result, regErr := h.Register.Create(r.Context(), id, body)
	if regErr != nil {
		writeAPIError(w, regErr.Status, regErr.Code, id)
		return
	}
	writeJSON(w, http.StatusCreated, id, result)
}

func (h Handler) syncRepository(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Sync == nil {
		writeAPIError(w, http.StatusInternalServerError, register.NotPersisted, id)
		return
	}
	opID, status, err := h.Sync.Start(r.Context(), r.PathValue("repositoryID"), id)
	if err != nil {
		statusCode := http.StatusBadRequest
		if se, ok := err.(interface{ StatusCode() int }); ok {
			statusCode = se.StatusCode()
		}
		writeAPIError(w, statusCode, err.Error(), id)
		return
	}
	writeJSON(w, http.StatusAccepted, id, map[string]any{
		"operation_id":   opID,
		"status":         status,
		"correlation_id": id,
	})
}

func writeAPIError(w http.ResponseWriter, status int, code, correlationID string) {
	writeJSON(w, status, correlationID, errorEnvelope{
		Error: errorBody{Code: code, Message: code, CorrelationID: correlationID},
	})
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code          string `json:"code"`
	Message       string `json:"message"`
	CorrelationID string `json:"correlation_id"`
}

func (h Handler) healthz(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	writeJSON(w, http.StatusOK, id, map[string]string{
		"status":         "up",
		"correlation_id": id,
	})
}

func (h Handler) readyz(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	now := time.Now().UTC()
	if h.Now != nil {
		now = h.Now().UTC()
	}
	status := "down"
	code := http.StatusServiceUnavailable
	bodyStatus := "not_ready"
	if h.Ready != nil && h.Ready(r.Context()) == nil {
		status = "up"
		code = http.StatusOK
		bodyStatus = "ready"
	}
	writeJSON(w, code, id, readiness{
		Status:        bodyStatus,
		CorrelationID: id,
		Checks: []componentHealth{{
			Name:      "database",
			Status:    status,
			CheckedAt: &now,
		}},
	})
}

type readiness struct {
	Status        string            `json:"status"`
	CorrelationID string            `json:"correlation_id"`
	Checks        []componentHealth `json:"checks"`
}

type componentHealth struct {
	Name      string     `json:"name"`
	Status    string     `json:"status"`
	CheckedAt *time.Time `json:"checked_at"`
}

func writeJSON(w http.ResponseWriter, status int, correlationID string, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Correlation-ID", correlationID)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func correlationID(r *http.Request) string {
	id := r.Header.Get("X-Correlation-ID")
	if validCorrelation(id) {
		return id
	}
	return newCorrelation()
}

func validCorrelation(id string) bool {
	if len(id) < 1 || len(id) > 128 {
		return false
	}
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z':
		case c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
		case c == '_' || c == '-':
		default:
			return false
		}
	}
	return true
}

func newCorrelation() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "generated"
	}
	return hex.EncodeToString(buf[:])
}
