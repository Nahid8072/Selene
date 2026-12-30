package workspace

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode"
)

var credentialKeys = map[string]struct{}{
	"access_token":  {},
	"credential":    {},
	"authorization": {},
}

var allowedKeys = map[string]struct{}{
	"repository_id": {},
	"commit_sha":    {},
	"name":          {},
	"agent_label":   {},
}

type request struct {
	repositoryID string
	commitSHA    string
	name         string
	agentLabel   *string
}

func parseBody(body []byte) (request, *Error) {
	fields, err := parseObject(body)
	if err != nil {
		return request{}, fail(InvalidRequestBody, 400)
	}
	for key := range fields {
		if _, ok := credentialKeys[key]; ok {
			return request{}, fail(CredentialsNotAccepted, 400)
		}
	}
	for key := range fields {
		if _, ok := allowedKeys[key]; !ok {
			return request{}, fail(UnknownField, 400)
		}
	}
	var req request
	raw, ok := fields["repository_id"]
	if !ok {
		return request{}, fail(InvalidRequestBody, 400)
	}
	req.repositoryID, ok = jsonString(raw)
	if !ok || !validID(req.repositoryID) {
		return request{}, fail(InvalidRequestBody, 400)
	}
	raw, ok = fields["commit_sha"]
	if !ok {
		return request{}, fail(InvalidCommitSHA, 400)
	}
	req.commitSHA, ok = jsonString(raw)
	if !ok || !fullSHA(req.commitSHA) {
		return request{}, fail(InvalidCommitSHA, 400)
	}
	req.commitSHA = strings.ToLower(req.commitSHA)
	raw, ok = fields["name"]
	if !ok {
		return request{}, fail(InvalidRepositoryName, 400)
	}
	name, ok := jsonString(raw)
	if !ok {
		return request{}, fail(InvalidRepositoryName, 400)
	}
	nameValue, nameErr := normalizeName(name)
	if nameErr != nil {
		return request{}, nameErr
	}
	req.name = nameValue
	if raw, ok = fields["agent_label"]; ok {
		label, ok := jsonString(raw)
		if !ok {
			return request{}, fail(InvalidRequestBody, 400)
		}
		trimmed := strings.TrimFunc(label, unicode.IsSpace)
		if trimmed != "" {
			if badLabel(trimmed) {
				return request{}, fail(InvalidRequestBody, 400)
			}
			req.agentLabel = &trimmed
		}
	}
	return req, nil
}

func parseObject(body []byte) (map[string]json.RawMessage, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, io.ErrUnexpectedEOF
	}
	fields := make(map[string]json.RawMessage)
	duplicate := false
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, io.ErrUnexpectedEOF
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		if _, exists := fields[key]; exists {
			duplicate = true
		}
		fields[key] = append(json.RawMessage(nil), raw...)
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') || duplicate {
		return nil, io.ErrUnexpectedEOF
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, io.ErrUnexpectedEOF
	}
	return fields, nil
}

func jsonString(raw json.RawMessage) (string, bool) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func normalizeName(raw string) (string, *Error) {
	trimmed := strings.TrimFunc(raw, unicode.IsSpace)
	count := 0
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return "", fail(InvalidRepositoryName, 400)
		}
		count++
	}
	if count < 1 || count > 128 {
		return "", fail(InvalidRepositoryName, 400)
	}
	return trimmed, nil
}

func badLabel(value string) bool {
	count := 0
	for _, r := range value {
		if unicode.IsControl(r) {
			return true
		}
		count++
	}
	return count > 128
}

func validID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func fullSHA(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}
