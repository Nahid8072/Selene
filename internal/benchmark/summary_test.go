package benchmark

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHostUnknownIsNull(t *testing.T) {
	raw, err := json.Marshal(hostInfo{})
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{`"cpus":null`, `"memory_bytes":null`, `"free_disk_bytes":null`} {
		if !strings.Contains(text, want) {
			t.Fatalf("%s missing from %s", want, text)
		}
	}
	if strings.Contains(text, ":0") {
		t.Fatalf("zero stored for unknown host: %s", text)
	}
}

func TestReadHostOmitsFailedReadings(t *testing.T) {
	info := readHost(t.TempDir())
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if info.CPUs != nil && *info.CPUs <= 0 {
		t.Fatalf("cpu %d", *info.CPUs)
	}
	if info.Memory != nil && *info.Memory <= 0 {
		t.Fatalf("memory %d", *info.Memory)
	}
	if info.FreeDisk != nil && *info.FreeDisk < 0 {
		t.Fatalf("disk %d", *info.FreeDisk)
	}
	if strings.Contains(string(raw), ":0,") || strings.HasSuffix(string(raw), ":0}") {
		t.Fatalf("zero substitute %s", raw)
	}
}

func TestColdEndToEndIsSeparateFromBatchThroughput(t *testing.T) {
	success := 1
	got := trialMeasures([]int64{22_000_000}, &success, map[string]any{
		"batch_prepare_ns":     float64(1_600_000),
		"workspace_batch_ns":   float64(28_400_000),
		"mirror_population_ns": float64(19_343_000_000),
		"cold_total_ns":        float64(19_371_400_000),
	})
	batchRate := got["workspace_batch_throughput_per_second"].(float64)
	end := got["cold_end_to_end_throughput_per_second"].(float64)
	if batchRate < 35 || batchRate > 36 {
		t.Fatalf("batch throughput %v", batchRate)
	}
	if end < 0.051 || end > 0.052 {
		t.Fatalf("end-to-end throughput %v", end)
	}
	if got["sum_worker_interval_ms"].(float64) != 22 {
		t.Fatal(got["sum_worker_interval_ms"])
	}
	if _, labeled := got["workspace_throughput_per_second"]; labeled {
		t.Fatal("summed worker time was labeled as batch throughput")
	}
	plain := trialMeasures([]int64{22_000_000}, &success, nil)
	if plain["cold_end_to_end_throughput_per_second"] != nil || plain["workspace_batch_throughput_per_second"] != nil {
		t.Fatal("missing batch wall produced a throughput")
	}
}
