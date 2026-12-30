package httpapi

import "net/http"

// securityStatus is the OpenAPI SecurityStatus document.
// D13 keeps enforcement unimplemented and the five controls deferred.
type securityStatus struct {
	Enforcement           string `json:"enforcement"`
	IAM                   string `json:"iam"`
	APIKeys               string `json:"api_keys"`
	EnterpriseCredentials string `json:"enterprise_credentials"`
	Email                 string `json:"email"`
	Webhooks              string `json:"webhooks"`
	CorrelationID         string `json:"correlation_id"`
}

func (h Handler) security(w http.ResponseWriter, r *http.Request) {
	id := correlationID(r)
	writeJSON(w, http.StatusOK, id, securityStatus{
		Enforcement:           "not_enforced",
		IAM:                   "deferred",
		APIKeys:               "deferred",
		EnterpriseCredentials: "deferred",
		Email:                 "deferred",
		Webhooks:              "deferred",
		CorrelationID:         id,
	})
}
