package register

import (
	"bytes"
	"encoding/json"
	"io"
)

var (
	credentialKeys = map[string]struct{}{
		"access_token":  {},
		"credential":    {},
		"authorization": {},
	}
	allowedKeys = map[string]struct{}{
		"name":           {},
		"remote_url":     {},
		"provider":       {},
		"default_branch": {},
	}
	providers = map[string]struct{}{
		"github":      {},
		"gitlab":      {},
		"self_hosted": {},
		"other":       {},
	}
)

type request struct {
	name          string
	remoteURL     string
	defaultBranch string
	provider      string
	hasProvider   bool
	hasName       bool
	hasRemote     bool
	hasBranch     bool
}

// parseBody applies D44 stages 1–4. Name, branch, and URL content are later.
func parseBody(body []byte) (request, *Error) {
	fields, err := parseObject(body)
	if err != nil {
		return request{}, failCode(InvalidRequestBody)
	}
	for key := range fields {
		if _, ok := credentialKeys[key]; ok {
			return request{}, failCode(CredentialsNotAccepted)
		}
	}
	for key := range fields {
		if _, ok := allowedKeys[key]; !ok {
			return request{}, failCode(UnknownField)
		}
	}
	var req request
	if raw, ok := fields["name"]; ok {
		value, ok := jsonString(raw)
		if !ok {
			return request{}, failCode(InvalidRequestBody)
		}
		req.name = value
		req.hasName = true
	}
	if raw, ok := fields["remote_url"]; ok {
		value, ok := jsonString(raw)
		if !ok {
			return request{}, failCode(InvalidRequestBody)
		}
		req.remoteURL = value
		req.hasRemote = true
	}
	if raw, ok := fields["default_branch"]; ok {
		value, ok := jsonString(raw)
		if !ok {
			return request{}, failCode(InvalidRequestBody)
		}
		req.defaultBranch = value
		req.hasBranch = true
	}
	if raw, ok := fields["provider"]; ok {
		value, ok := jsonString(raw)
		if !ok {
			return request{}, failCode(InvalidRequestBody)
		}
		if _, known := providers[value]; !known {
			return request{}, failCode(InvalidProvider)
		}
		req.provider = value
		req.hasProvider = true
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
	if err != nil || tok == nil {
		return nil, io.ErrUnexpectedEOF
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
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}
