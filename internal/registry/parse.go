package registry

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
)

var credentialKeys = map[string]struct{}{
	"access_token":  {},
	"credential":    {},
	"authorization": {},
}

var datasetKeys = map[string]struct{}{
	"id":            {},
	"kind":          {},
	"name":          {},
	"repository_id": {},
	"commit_sha":    {},
	"generator":     {},
}

var configurationKeys = map[string]struct{}{
	"id":                  {},
	"preset":              {},
	"protocol":            {},
	"arms":                {},
	"concurrencies":       {},
	"cache_states":        {},
	"repetitions":         {},
	"scope":               {},
	"dataset_id":          {},
	"commit_sha":          {},
	"seed":                {},
	"optimized_git_flags": {},
	"correlation_id":      {},
}

var publicDatasets = map[string]string{
	"repo_react":      "react",
	"repo_kubernetes": "kubernetes",
	"repo_linux":      "linux",
	"repo_vscode":     "vscode",
}

var generatorKeys = []string{
	"file_count",
	"file_size_bytes",
	"history_depth",
	"binary_text_ratio",
	"shared_path_overlap",
	"seed",
}

type datasetRequest struct {
	id           string
	kind         string
	name         string
	repositoryID *string
	generator    *string
}

type configurationRequest struct {
	id        string
	preset    string
	protocol  *string
	arms      []string
	conc      []int32
	caches    []string
	reps      int32
	scope     string
	datasetID string
	seed      *int32
	flags     []string
	flagsJSON string
}

func parseDataset(body []byte) (datasetRequest, *Error) {
	fields, err := parseObject(body)
	if err != nil {
		return datasetRequest{}, fail(InvalidRequestBody, 400)
	}
	if apiErr := rejectKeys(fields, datasetKeys); apiErr != nil {
		return datasetRequest{}, apiErr
	}
	id, apiErr := requiredString(fields, "id")
	if apiErr != nil {
		return datasetRequest{}, apiErr
	}
	kind, apiErr := requiredString(fields, "kind")
	if apiErr != nil {
		return datasetRequest{}, apiErr
	}
	name, apiErr := requiredString(fields, "name")
	if apiErr != nil {
		return datasetRequest{}, apiErr
	}
	if apiErr := rejectCommit(fields["commit_sha"]); apiErr != nil {
		return datasetRequest{}, apiErr
	}
	repo, apiErr := optionalID(fields, "repository_id")
	if apiErr != nil {
		return datasetRequest{}, apiErr
	}
	generator, apiErr := generatorJSON(fields["generator"])
	if apiErr != nil {
		return datasetRequest{}, apiErr
	}
	req := datasetRequest{id: id, kind: kind, name: name, repositoryID: repo, generator: generator}
	if apiErr := checkDatasetShape(req); apiErr != nil {
		return datasetRequest{}, apiErr
	}
	return req, nil
}

func checkDatasetShape(req datasetRequest) *Error {
	if want, ok := publicDatasets[req.id]; ok {
		if req.kind != "public_repository" || req.name != want || req.repositoryID == nil || req.generator != nil {
			return fail(InvalidRequestBody, 400)
		}
		return nil
	}
	if req.id == "dataset_synthetic_overlap" {
		if req.kind != "synthetic" || req.name != "synthetic-overlap" || req.repositoryID != nil || req.generator == nil {
			return fail(InvalidRequestBody, 400)
		}
		return nil
	}
	if !validID(req.id) || req.kind != "public_repository" || req.repositoryID == nil || req.generator != nil || !validDatasetName(req.name) {
		return fail(InvalidRequestBody, 400)
	}
	return nil
}

func validDatasetName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return name[0] >= 'a' && name[0] <= 'z'
}

func parseConfiguration(body []byte) (configurationRequest, *Error) {
	fields, err := parseObject(body)
	if err != nil {
		return configurationRequest{}, fail(InvalidRequestBody, 400)
	}
	if apiErr := rejectKeys(fields, configurationKeys); apiErr != nil {
		return configurationRequest{}, apiErr
	}
	id, apiErr := requiredString(fields, "id")
	if apiErr != nil || !validID(id) {
		return configurationRequest{}, fail(InvalidRequestBody, 400)
	}
	preset, apiErr := requiredString(fields, "preset")
	if apiErr != nil {
		return configurationRequest{}, apiErr
	}
	if preset != "research" && preset != "demonstration" {
		return configurationRequest{}, fail(InvalidRequestBody, 400)
	}
	protocol, apiErr := optionalProtocol(fields["protocol"], preset)
	if apiErr != nil {
		return configurationRequest{}, apiErr
	}
	arms, apiErr := stringArray(fields, "arms")
	if apiErr != nil || !validArms(preset, arms) {
		return configurationRequest{}, fail(InvalidRequestBody, 400)
	}
	conc, apiErr := intArray(fields, "concurrencies")
	if apiErr != nil || !validConc(preset, conc) {
		return configurationRequest{}, fail(InvalidRequestBody, 400)
	}
	caches, apiErr := stringArray(fields, "cache_states")
	if apiErr != nil || !validCaches(caches) {
		return configurationRequest{}, fail(InvalidRequestBody, 400)
	}
	reps, apiErr := requiredInt32(fields, "repetitions")
	if apiErr != nil || reps < 1 || (preset == "research" && reps < 5) {
		return configurationRequest{}, fail(InvalidRequestBody, 400)
	}
	scope, apiErr := requiredString(fields, "scope")
	if apiErr != nil || (scope != "full" && scope != "sparse") {
		return configurationRequest{}, fail(InvalidRequestBody, 400)
	}
	datasetID, apiErr := requiredString(fields, "dataset_id")
	if apiErr != nil || !validID(datasetID) {
		return configurationRequest{}, fail(InvalidRequestBody, 400)
	}
	if apiErr := rejectCommit(fields["commit_sha"]); apiErr != nil {
		return configurationRequest{}, apiErr
	}
	seed, present, apiErr := optionalInt32(fields, "seed")
	if apiErr != nil {
		return configurationRequest{}, apiErr
	}
	flags, apiErr := flagArray(fields["optimized_git_flags"])
	if apiErr != nil {
		return configurationRequest{}, apiErr
	}
	if !contains(arms, "optimized_git") && len(flags) != 0 {
		return configurationRequest{}, fail(InvalidRequestBody, 400)
	}
	rawFlags, mErr := json.Marshal(flags)
	if mErr != nil {
		return configurationRequest{}, fail(InvalidRequestBody, 400)
	}
	var seedPtr *int32
	if present {
		seedPtr = &seed
	}
	return configurationRequest{
		id: id, preset: preset, protocol: protocol, arms: arms, conc: conc, caches: caches,
		reps: reps, scope: scope, datasetID: datasetID, seed: seedPtr, flags: flags, flagsJSON: string(rawFlags),
	}, nil
}

func rejectKeys(fields map[string]json.RawMessage, allowed map[string]struct{}) *Error {
	for key := range fields {
		if _, ok := credentialKeys[key]; ok {
			return fail(CredentialsNotAccepted, 400)
		}
	}
	for key := range fields {
		if _, ok := allowed[key]; !ok {
			return fail(UnknownField, 400)
		}
	}
	return nil
}

func rejectCommit(raw json.RawMessage) *Error {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return fail(InvalidRequestBody, 400)
	}
	return fail(InvalidCommitSHA, 400)
}

func generatorJSON(raw json.RawMessage) (*string, *Error) {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	fields, err := parseObject(raw)
	if err != nil {
		return nil, fail(InvalidRequestBody, 400)
	}
	if len(fields) != len(generatorKeys) {
		return nil, fail(InvalidRequestBody, 400)
	}
	values := make(map[string]string, len(generatorKeys))
	for _, key := range generatorKeys {
		token, ok := fields[key]
		if !ok {
			return nil, fail(InvalidRequestBody, 400)
		}
		lexeme, apiErr := numberLexeme(token, key == "binary_text_ratio" || key == "shared_path_overlap")
		if apiErr != nil {
			return nil, apiErr
		}
		values[key] = lexeme
	}
	var buf strings.Builder
	buf.WriteByte('{')
	for i, key := range generatorKeys {
		if i > 0 {
			buf.WriteByte(',')
		}
		encoded, _ := json.Marshal(key)
		buf.Write(encoded)
		buf.WriteByte(':')
		buf.WriteString(values[key])
	}
	buf.WriteByte('}')
	text := buf.String()
	return &text, nil
}

func numberLexeme(raw json.RawMessage, ratio bool) (string, *Error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var number json.Number
	if err := dec.Decode(&number); err != nil {
		return "", fail(InvalidRequestBody, 400)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return "", fail(InvalidRequestBody, 400)
	}
	token := number.String()
	if !jsonNumber(token) {
		return "", fail(InvalidRequestBody, 400)
	}
	if !ratio && !jsonInteger(token) {
		return "", fail(InvalidRequestBody, 400)
	}
	return token, nil
}

func jsonInteger(token string) bool {
	if token == "" || token == "-" {
		return false
	}
	i := 0
	if token[0] == '-' {
		i = 1
	}
	if i >= len(token) {
		return false
	}
	if token[i] == '0' {
		return len(token) == i+1
	}
	for ; i < len(token); i++ {
		if token[i] < '0' || token[i] > '9' {
			return false
		}
	}
	return true
}

func jsonNumber(token string) bool {
	if _, err := json.Marshal(json.Number(token)); err != nil {
		return false
	}
	var value json.Number
	if err := json.Unmarshal([]byte(token), &value); err != nil || value.String() != token {
		return false
	}
	return true
}

func requiredString(fields map[string]json.RawMessage, key string) (string, *Error) {
	raw, ok := fields[key]
	if !ok {
		return "", fail(InvalidRequestBody, 400)
	}
	text, ok := jsonString(raw)
	if !ok || text == "" {
		return "", fail(InvalidRequestBody, 400)
	}
	return text, nil
}

func optionalID(fields map[string]json.RawMessage, key string) (*string, *Error) {
	raw, ok := fields[key]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	text, ok := jsonString(raw)
	if !ok || !validID(text) {
		return nil, fail(InvalidRequestBody, 400)
	}
	return &text, nil
}

func optionalProtocol(raw json.RawMessage, preset string) (*string, *Error) {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if preset == "research" {
			return nil, fail(InvalidRequestBody, 400)
		}
		return nil, nil
	}
	text, ok := jsonString(raw)
	if !ok || text != "foundation-07" || preset != "research" {
		return nil, fail(InvalidRequestBody, 400)
	}
	return &text, nil
}

func stringArray(fields map[string]json.RawMessage, key string) ([]string, *Error) {
	raw, ok := fields[key]
	if !ok {
		return nil, fail(InvalidRequestBody, 400)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('[') {
		return nil, fail(InvalidRequestBody, 400)
	}
	var out []string
	for dec.More() {
		var item json.RawMessage
		if err := dec.Decode(&item); err != nil {
			return nil, fail(InvalidRequestBody, 400)
		}
		text, ok := jsonString(item)
		if !ok || text == "" {
			return nil, fail(InvalidRequestBody, 400)
		}
		out = append(out, text)
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim(']') {
		return nil, fail(InvalidRequestBody, 400)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fail(InvalidRequestBody, 400)
	}
	if len(out) == 0 {
		return nil, fail(InvalidRequestBody, 400)
	}
	return out, nil
}

func intArray(fields map[string]json.RawMessage, key string) ([]int32, *Error) {
	raw, ok := fields[key]
	if !ok {
		return nil, fail(InvalidRequestBody, 400)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('[') {
		return nil, fail(InvalidRequestBody, 400)
	}
	var out []int32
	for dec.More() {
		var item json.RawMessage
		if err := dec.Decode(&item); err != nil {
			return nil, fail(InvalidRequestBody, 400)
		}
		number, apiErr := numberLexeme(item, false)
		if apiErr != nil {
			return nil, apiErr
		}
		value, err := strconv.ParseInt(number, 10, 32)
		if err != nil || value < 1 {
			return nil, fail(InvalidRequestBody, 400)
		}
		out = append(out, int32(value))
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim(']') {
		return nil, fail(InvalidRequestBody, 400)
	}
	if len(out) == 0 {
		return nil, fail(InvalidRequestBody, 400)
	}
	return out, nil
}

func requiredInt32(fields map[string]json.RawMessage, key string) (int32, *Error) {
	raw, ok := fields[key]
	if !ok {
		return 0, fail(InvalidRequestBody, 400)
	}
	number, apiErr := numberLexeme(raw, false)
	if apiErr != nil {
		return 0, apiErr
	}
	value, err := strconv.ParseInt(number, 10, 32)
	if err != nil {
		return 0, fail(InvalidRequestBody, 400)
	}
	return int32(value), nil
}

func optionalInt32(fields map[string]json.RawMessage, key string) (int32, bool, *Error) {
	raw, ok := fields[key]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return 0, false, nil
	}
	number, apiErr := numberLexeme(raw, false)
	if apiErr != nil {
		return 0, false, apiErr
	}
	value, err := strconv.ParseInt(number, 10, 32)
	if err != nil {
		return 0, false, fail(InvalidRequestBody, 400)
	}
	return int32(value), true, nil
}

func flagArray(raw json.RawMessage) ([]string, *Error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return []string{}, nil
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, fail(InvalidRequestBody, 400)
	}
	values, apiErr := stringArray(map[string]json.RawMessage{"optimized_git_flags": raw}, "optimized_git_flags")
	if apiErr != nil && bytes.Equal(bytes.TrimSpace(raw), []byte("[]")) {
		return []string{}, nil
	}
	return values, apiErr
}

func validArms(preset string, arms []string) bool {
	seen := map[string]struct{}{}
	for _, arm := range arms {
		switch arm {
		case "standard_git", "optimized_git", "selene":
		default:
			return false
		}
		if _, ok := seen[arm]; ok {
			return false
		}
		seen[arm] = struct{}{}
	}
	if preset == "research" {
		return len(seen) == 3
	}
	return len(arms) >= 1
}

func validConc(preset string, values []int32) bool {
	if preset != "research" {
		return true
	}
	allowed := map[int32]struct{}{1: {}, 5: {}, 10: {}, 25: {}, 50: {}, 100: {}}
	for _, value := range values {
		if _, ok := allowed[value]; !ok {
			return false
		}
	}
	return true
}

func validCaches(values []string) bool {
	seen := map[string]struct{}{}
	for _, value := range values {
		if value != "cold" && value != "warm" {
			return false
		}
		if _, ok := seen[value]; ok {
			return false
		}
		seen[value] = struct{}{}
	}
	return len(values) >= 1
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func validID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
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
