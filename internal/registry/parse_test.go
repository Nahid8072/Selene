package registry

import "testing"

func TestGeneratorTypesAndDuplicates(t *testing.T) {
	ok := `{
		"id":"dataset_synthetic_overlap","kind":"synthetic","name":"synthetic-overlap",
		"repository_id":null,"commit_sha":null,
		"generator":{
			"file_count":9007199254740993,
			"file_size_bytes":128,
			"history_depth":2,
			"binary_text_ratio":0.25,
			"shared_path_overlap":1e-1,
			"seed":7
		}
	}`
	req, err := parseDataset([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	if req.generator == nil || !containsText(*req.generator, "9007199254740993") || !containsText(*req.generator, "0.25") || !containsText(*req.generator, "1e-1") {
		t.Fatalf("generator %v", req.generator)
	}
	if _, err := parseDataset([]byte(`{"id":"dataset_synthetic_overlap","kind":"synthetic","name":"synthetic-overlap","generator":{"file_count":1.5,"file_size_bytes":1,"history_depth":1,"binary_text_ratio":0,"shared_path_overlap":0,"seed":1}}`)); err == nil || err.Code != InvalidRequestBody {
		t.Fatalf("%v", err)
	}
	if _, err := parseDataset([]byte(`{"id":"dataset_synthetic_overlap","kind":"synthetic","name":"synthetic-overlap","generator":{"file_count":1,"file_count":2,"file_size_bytes":1,"history_depth":1,"binary_text_ratio":0,"shared_path_overlap":0,"seed":1}}`)); err == nil || err.Code != InvalidRequestBody {
		t.Fatalf("%v", err)
	}
	if _, err := parseDataset([]byte(`{"id":"dataset_synthetic_overlap","kind":"synthetic","name":"synthetic-overlap","generator":{"file_count":1,"file_size_bytes":1,"history_depth":1,"binary_text_ratio":0,"shared_path_overlap":0,"seed":1,"extra":1}}`)); err == nil || err.Code != InvalidRequestBody {
		t.Fatalf("%v", err)
	}
	if _, err := parseDataset([]byte(`{"id":"repo_react","kind":"public_repository","name":"react","repository_id":"11111111-1111-4111-8111-111111111111","commit_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`)); err == nil || err.Code != InvalidCommitSHA {
		t.Fatalf("%v", err)
	}
	extra, err := parseDataset([]byte(`{"id":"repo_flask","kind":"public_repository","name":"flask","repository_id":"11111111-1111-4111-8111-111111111111"}`))
	if err != nil || extra.id != "repo_flask" || extra.repositoryID == nil {
		t.Fatalf("%v", err)
	}
	if _, err := parseDataset([]byte(`{"id":"repo_other","kind":"public_repository","name":"other"}`)); err == nil || err.Code != InvalidRequestBody {
		t.Fatalf("%v", err)
	}
	if _, err := parseDataset([]byte(`{"id":"repo_react","kind":"public_repository","name":"flask","repository_id":"11111111-1111-4111-8111-111111111111"}`)); err == nil || err.Code != InvalidRequestBody {
		t.Fatalf("%v", err)
	}
}

func containsText(value, part string) bool {
	return len(value) >= len(part) && (value == part || len(part) == 0 || containsSlice(value, part))
}

func containsSlice(value, part string) bool {
	for i := 0; i+len(part) <= len(value); i++ {
		if value[i:i+len(part)] == part {
			return true
		}
	}
	return false
}
