package benchmark

import (
	"encoding/json"
	"strings"
	"testing"
)

func evidenceLine(extra string) []byte {
	return []byte(`{"arm":"selene","cache_state":"cold","concurrency":1,"repetition":1,"worker_index":0,"status":"succeeded"` + extra + "}\n")
}

func TestRecoveredMeasurementAvailability(t *testing.T) {
	for _, tc := range []struct {
		name, extra string
		want        *int64
	}{
		{"missing", "", nil}, {"null", `,"duration_ns":null`, nil},
		{"zero", `,"duration_ns":0`, int64ptr(0)}, {"valid", `,"duration_ns":12500000`, int64ptr(12)},
		{"negative", `,"duration_ns":-1`, nil}, {"wrong_type", `,"duration_ns":"123"`, nil},
		{"fraction", `,"duration_ns":0.1`, nil}, {"overflow", `,"duration_ns":9223372036854775808`, nil},
		{"wall_clock", `,"start":"2026-01-01T00:00:00Z","end":"2026-01-01T00:00:00.012Z"`, int64ptr(12)},
		{"malformed_wall", `,"start":"bad","end":"2026-01-01T00:00:00Z"`, nil},
		{"reversed_wall", `,"start":"2026-01-02T00:00:00Z","end":"2026-01-01T00:00:00Z"`, nil},
		{"null_overrides_wall", `,"duration_ns":null,"start":"2026-01-01T00:00:00Z","end":"2026-01-01T00:00:00Z"`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, got := batchEvidence(evidenceLine(tc.extra), cell{"selene", "cold", 1, 1})
			if s == nil || *s != 1 || f == nil || *f != 0 {
				t.Fatal("recorded outcomes lost")
			}
			if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
				t.Fatalf("latency %v, want %v", got, tc.want)
			}
		})
	}
}

func int64ptr(n int64) *int64 { return &n }

func TestRecoveredWorkerEvidenceRequiresCompleteOutcomes(t *testing.T) {
	valid := string(evidenceLine(`,"duration_ns":1`))
	for _, body := range []string{"", strings.TrimSuffix(valid, "\n"), valid + valid,
		strings.Replace(valid, `"worker_index":0`, `"worker_index":2`, 1),
		strings.Replace(valid, `"status":"succeeded"`, `"status":"unknown"`, 1),
		strings.Replace(valid, `"arm":"selene"`, `"arm":"standard_git"`, 1),
		`{"status":"succeeded"}` + "\n",
	} {
		s, f, lat := batchEvidence([]byte(body), cell{"selene", "cold", 1, 1})
		if s != nil || f != nil || lat != nil {
			t.Fatal("incomplete evidence invented outcomes")
		}
	}
	failed := strings.Replace(valid, `"status":"succeeded"`, `"status": "failed", "error_code":"text containing succeeded"`, 1)
	s, f, _ := batchEvidence([]byte(failed), cell{"selene", "cold", 1, 1})
	if s == nil || *s != 0 || f == nil || *f != 1 {
		t.Fatal("failed worker not counted")
	}
}

func TestWorkerDurationSerializationPreservesZeroAndNull(t *testing.T) {
	for _, ns := range []*int64{nil, int64ptr(0)} {
		raw, err := json.Marshal(workerLine{DurationNS: ns})
		if err != nil {
			t.Fatal(err)
		}
		want := `"duration_ns":null`
		if ns != nil {
			want = `"duration_ns":0`
		}
		if !strings.Contains(string(raw), want) {
			t.Fatal(string(raw))
		}
	}
}
