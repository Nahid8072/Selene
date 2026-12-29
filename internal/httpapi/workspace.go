package httpapi

import (
	"io"
	"net/http"

	"selene/internal/register"
	"selene/internal/workspace"
)

func (h Handler) createWorkspace(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, register.InvalidRequestBody, id)
		return
	}
	if h.Workspaces == nil {
		writeAPIError(w, http.StatusInternalServerError, workspace.NotPersisted, id)
		return
	}
	accepted, apiErr := h.Workspaces.Create(r.Context(), id, body)
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusAccepted, id, map[string]any{
		"operation_id":   accepted.OperationID,
		"workspace_id":   accepted.WorkspaceID,
		"status":         accepted.Status,
		"correlation_id": id,
	})
}

func (h Handler) listWorkspaces(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Workspaces == nil {
		writeAPIError(w, http.StatusInternalServerError, workspace.NotPersisted, id)
		return
	}
	page, apiErr := h.Workspaces.List(r.Context(), id, r.URL.Query().Get("repository_id"), r.URL.Query().Get("page"), r.URL.Query().Get("page_size"))
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, page)
}

func (h Handler) getWorkspace(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Workspaces == nil {
		writeAPIError(w, http.StatusInternalServerError, workspace.NotPersisted, id)
		return
	}
	body, apiErr := h.Workspaces.Get(r.Context(), r.PathValue("workspaceID"), id)
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, body)
}

func (h Handler) destroyWorkspace(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Workspaces == nil {
		writeAPIError(w, http.StatusInternalServerError, workspace.NotPersisted, id)
		return
	}
	accepted, apiErr := h.Workspaces.Destroy(r.Context(), r.PathValue("workspaceID"), id)
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusAccepted, id, map[string]any{
		"operation_id":   accepted.OperationID,
		"workspace_id":   accepted.WorkspaceID,
		"status":         accepted.Status,
		"correlation_id": id,
	})
}

func (h Handler) getOperation(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	if h.Workspaces == nil || h.Workspaces.Pool == nil {
		writeAPIError(w, http.StatusInternalServerError, workspace.NotPersisted, id)
		return
	}
	body, apiErr := h.Workspaces.GetOperation(r.Context(), r.PathValue("operationID"), id)
	if apiErr != nil {
		writeAPIError(w, apiErr.Status, apiErr.Code, id)
		return
	}
	writeJSON(w, http.StatusOK, id, body)
}
