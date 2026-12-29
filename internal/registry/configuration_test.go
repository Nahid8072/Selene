package registry

import (
	"strings"
	"testing"
)

const validResearch = `{
	"id":"configuration_research_full",
	"preset":"research",
	"protocol":"foundation-07",
	"arms":["standard_git","optimized_git","selene"],
	"concurrencies":[1,5,10],
	"cache_states":["cold","warm"],
	"repetitions":5,
	"scope":"full",
	"dataset_id":"repo_chi",
	"seed":42,
	"optimized_git_flags":["--filter=blob:none"]
}`

const validDemo = `{
	"id":"configuration_demo",
	"preset":"demonstration",
	"arms":["selene"],
	"concurrencies":[3],
	"cache_states":["warm"],
	"repetitions":1,
	"scope":"sparse",
	"dataset_id":"repo_chi"
}`

func TestParseConfigurationAcceptsResearchPreset(t *testing.T) {
	req, err := parseConfiguration([]byte(validResearch))
	if err != nil {
		t.Fatalf("unexpected error %v", err)
	}
	if req.id != "configuration_research_full" || req.preset != "research" || req.scope != "full" {
		t.Fatalf("unexpected request %+v", req)
	}
	if req.protocol == nil || *req.protocol != "foundation-07" {
		t.Fatalf("protocol = %v", req.protocol)
	}
	if len(req.arms) != 3 || len(req.conc) != 3 || len(req.caches) != 2 || req.reps != 5 {
		t.Fatalf("arrays not parsed: %+v", req)
	}
	if req.seed == nil || *req.seed != 42 {
		t.Fatalf("seed = %v", req.seed)
	}
	if req.flagsJSON != `["--filter=blob:none"]` {
		t.Fatalf("flagsJSON = %s", req.flagsJSON)
	}
}

func TestParseConfigurationAcceptsDemonstrationDefaults(t *testing.T) {
	req, err := parseConfiguration([]byte(validDemo))
	if err != nil {
		t.Fatalf("unexpected error %v", err)
	}
	if req.protocol != nil {
		t.Fatalf("demonstration protocol should be nil, got %v", *req.protocol)
	}
	if req.seed != nil {
		t.Fatal("seed should be absent")
	}
	if req.flagsJSON != "[]" || len(req.flags) != 0 {
		t.Fatalf("flags = %v %s", req.flags, req.flagsJSON)
	}
	if req.conc[0] != 3 {
		t.Fatalf("demonstration allows any positive concurrency, got %v", req.conc)
	}
}

// mutate replaces one top-level field of the valid research body.
func mutate(t *testing.T, body, field, value string) string {
	t.Helper()
	start := strings.Index(body, `"`+field+`":`)
	if start < 0 {
		t.Fatalf("field %s missing", field)
	}
	rest := body[start:]
	end := strings.IndexAny(rest, "\n")
	line := rest[:end]
	comma := ""
	if strings.HasSuffix(line, ",") {
		comma = ","
	}
	return body[:start] + `"` + field + `":` + value + comma + rest[end:]
}

func remove(t *testing.T, body, field string) string {
	t.Helper()
	start := strings.Index(body, `"`+field+`":`)
	if start < 0 {
		t.Fatalf("field %s missing", field)
	}
	end := strings.Index(body[start:], "\n")
	return body[:start] + body[start+end+1:]
}

func TestParseConfigurationRejects(t *testing.T) {
	cases := []struct {
		name string
		body string
		code string
	}{
		{"empty body", ``, InvalidRequestBody},
		{"not an object", `[]`, InvalidRequestBody},
		{"trailing data", validDemo + `{}`, InvalidRequestBody},
		{"credential key", strings.Replace(validDemo, `"id"`, `"access_token":"x","id"`, 1), CredentialsNotAccepted},
		{"unknown key", strings.Replace(validDemo, `"id"`, `"colour":"blue","id"`, 1), UnknownField},
		{"bad id", mutate(t, validDemo, "id", `"bad id!"`), InvalidRequestBody},
		{"missing id", remove(t, validDemo, "id"), InvalidRequestBody},
		{"unknown preset", mutate(t, validDemo, "preset", `"quick"`), InvalidRequestBody},
		{"research without protocol", remove(t, validResearch, "protocol"), InvalidRequestBody},
		{"wrong protocol", mutate(t, validResearch, "protocol", `"foundation-08"`), InvalidRequestBody},
		{"protocol on demonstration", strings.Replace(validDemo, `"arms"`, `"protocol":"foundation-07","arms"`, 1), InvalidRequestBody},
		{"research needs three arms", mutate(t, validResearch, "arms", `["selene","standard_git"]`), InvalidRequestBody},
		{"unknown arm", mutate(t, validDemo, "arms", `["rsync"]`), InvalidRequestBody},
		{"duplicate arm", mutate(t, validDemo, "arms", `["selene","selene"]`), InvalidRequestBody},
		{"empty arms", mutate(t, validDemo, "arms", `[]`), InvalidRequestBody},
		{"arms not array", mutate(t, validDemo, "arms", `"selene"`), InvalidRequestBody},
		{"research concurrency not allowed", mutate(t, validResearch, "concurrencies", `[3]`), InvalidRequestBody},
		{"zero concurrency", mutate(t, validDemo, "concurrencies", `[0]`), InvalidRequestBody},
		{"fractional concurrency", mutate(t, validDemo, "concurrencies", `[1.5]`), InvalidRequestBody},
		{"empty concurrencies", mutate(t, validDemo, "concurrencies", `[]`), InvalidRequestBody},
		{"unknown cache state", mutate(t, validDemo, "cache_states", `["hot"]`), InvalidRequestBody},
		{"duplicate cache state", mutate(t, validDemo, "cache_states", `["warm","warm"]`), InvalidRequestBody},
		{"zero repetitions", mutate(t, validDemo, "repetitions", `0`), InvalidRequestBody},
		{"research needs five repetitions", mutate(t, validResearch, "repetitions", `4`), InvalidRequestBody},
		{"repetitions overflow", mutate(t, validDemo, "repetitions", `4294967296`), InvalidRequestBody},
		{"unknown scope", mutate(t, validDemo, "scope", `"partial"`), InvalidRequestBody},
		{"bad dataset id", mutate(t, validDemo, "dataset_id", `"repo chi"`), InvalidRequestBody},
		{"commit sha rejected", strings.Replace(validDemo, `"scope"`, `"commit_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","scope"`, 1), InvalidCommitSHA},
		{"non-string commit", strings.Replace(validDemo, `"scope"`, `"commit_sha":7,"scope"`, 1), InvalidRequestBody},
		{"fractional seed", mutate(t, validResearch, "seed", `1.5`), InvalidRequestBody},
		{"null flags", mutate(t, validResearch, "optimized_git_flags", `null`), InvalidRequestBody},
		{"flags without optimized arm", strings.Replace(validDemo, `"scope"`, `"optimized_git_flags":["--depth=1"],"scope"`, 1), InvalidRequestBody},
		{"duplicate key", strings.Replace(validDemo, `"scope":"sparse"`, `"scope":"sparse","scope":"full"`, 1), InvalidRequestBody},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseConfiguration([]byte(tc.body))
			if err == nil {
				t.Fatalf("expected %s, got success for %s", tc.code, tc.body)
			}
			if err.Code != tc.code || err.Status != 400 {
				t.Fatalf("got %s/%d, want %s/400", err.Code, err.Status, tc.code)
			}
		})
	}
}

func TestEmptyFlagArrayIsAccepted(t *testing.T) {
	req, err := parseConfiguration([]byte(mutate(t, validResearch, "optimized_git_flags", `[]`)))
	if err != nil {
		t.Fatalf("unexpected %v", err)
	}
	if req.flagsJSON != "[]" {
		t.Fatalf("flagsJSON = %s", req.flagsJSON)
	}
}

func TestPageBounds(t *testing.T) {
	page, size, err := pageBounds("", "")
	if err != nil || page != 1 || size != 20 {
		t.Fatalf("defaults = %d %d %v", page, size, err)
	}
	page, size, err = pageBounds("3", "100")
	if err != nil || page != 3 || size != 100 {
		t.Fatalf("explicit = %d %d %v", page, size, err)
	}
	for _, bad := range [][2]string{{"0", ""}, {"-1", ""}, {"x", ""}, {"", "0"}, {"", "101"}, {"", "ten"}} {
		if _, _, err := pageBounds(bad[0], bad[1]); err == nil || err.Code != PageOutOfRange {
			t.Fatalf("pageBounds(%q,%q) err = %v", bad[0], bad[1], err)
		}
	}
}

func TestPageRangeAndBody(t *testing.T) {
	if err := pageRange(1, 20, 0); err != nil {
		t.Fatalf("empty first page should be allowed: %v", err)
	}
	if err := pageRange(2, 20, 25); err != nil {
		t.Fatalf("second page should be allowed: %v", err)
	}
	if err := pageRange(3, 20, 25); err == nil || err.Code != PageOutOfRange {
		t.Fatalf("third page err = %v", err)
	}
	body := pageBody(2, 10, 11, []any{"x"}, "corr")
	if body["page"] != 2 || body["page_size"] != 10 || body["total"] != 11 || body["correlation_id"] != "corr" {
		t.Fatalf("body = %v", body)
	}
}

func TestDecodeFlags(t *testing.T) {
	flags, err := decodeFlags(nil)
	if err != nil || len(flags) != 0 {
		t.Fatalf("nil -> %v %v", flags, err)
	}
	flags, err = decodeFlags([]byte("null"))
	if err != nil || flags == nil || len(flags) != 0 {
		t.Fatalf("null -> %v %v", flags, err)
	}
	flags, err = decodeFlags([]byte(`["a","b"]`))
	if err != nil || len(flags) != 2 {
		t.Fatalf("array -> %v %v", flags, err)
	}
	if _, err := decodeFlags([]byte(`{`)); err == nil || err.Code != NotPersisted || err.Status != 500 {
		t.Fatalf("bad -> %v", err)
	}
}

func TestErrorType(t *testing.T) {
	var nilErr *Error
	if nilErr.Error() != "" {
		t.Fatal("nil error should stringify empty")
	}
	e := fail(NotFound, 0)
	if e.Error() != NotFound || e.StatusCode() != 400 {
		t.Fatalf("fail default status: %v %d", e, e.StatusCode())
	}
	if fail(NotFound, 404).StatusCode() != 404 {
		t.Fatal("explicit status lost")
	}
}

func TestValidHelpers(t *testing.T) {
	for _, ok := range []string{"repo_chi", "A-1", "x"} {
		if !validID(ok) {
			t.Fatalf("validID(%q) = false", ok)
		}
	}
	for _, bad := range []string{"", "a b", "a/b", "é"} {
		if validID(bad) {
			t.Fatalf("validID(%q) = true", bad)
		}
	}
	for _, ok := range []string{"chi", "a1-b"} {
		if !validDatasetName(ok) {
			t.Fatalf("validDatasetName(%q) = false", ok)
		}
	}
	for _, bad := range []string{"", "1abc", "Abc", "a_b", strings.Repeat("a", 65)} {
		if validDatasetName(bad) {
			t.Fatalf("validDatasetName(%q) = true", bad)
		}
	}
	for _, tok := range []string{"0", "-3", "42"} {
		if !jsonInteger(tok) {
			t.Fatalf("jsonInteger(%q) = false", tok)
		}
	}
	for _, tok := range []string{"", "-", "01", "1.0", "1e3"} {
		if jsonInteger(tok) {
			t.Fatalf("jsonInteger(%q) = true", tok)
		}
	}
}
