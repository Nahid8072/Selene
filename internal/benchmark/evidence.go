package benchmark

import (
	"bytes"
	"encoding/json"
	"math"
	"time"
)

// Decode outcomes independently of measurements: a corrupt clock value does
// not erase a recorded failure, but it cannot become a measured zero either.
type workerEvidence struct {
	Arm         string          `json:"arm"`
	Cache       string          `json:"cache_state"`
	Concurrency int             `json:"concurrency"`
	Repetition  int             `json:"repetition"`
	Index       *int            `json:"worker_index"`
	Status      string          `json:"status"`
	Duration    json.RawMessage `json:"duration_ns"`
	Start       json.RawMessage `json:"start"`
	End         json.RawMessage `json:"end"`
}

func (w workerEvidence) duration() *int64 {
	if len(w.Duration) != 0 {
		var ns *int64
		if json.Unmarshal(w.Duration, &ns) != nil || ns == nil || *ns < 0 {
			return nil
		}
		return ns
	}
	// Legacy artifacts may contain only actual wall-clock timestamps.
	var start, end time.Time
	if json.Unmarshal(w.Start, &start) != nil || json.Unmarshal(w.End, &end) != nil || start.IsZero() || end.IsZero() || end.Before(start) {
		return nil
	}
	ns := end.Sub(start).Nanoseconds()
	if ns == math.MaxInt64 {
		return nil
	}
	return &ns
}

func batchEvidence(body []byte, item cell) (success, failed *int, latency *int64) {
	if item.Concurrency < 1 || item.Concurrency > 100 || !bytes.HasSuffix(body, []byte{'\n'}) {
		return
	}
	rows := bytes.Split(bytes.TrimSuffix(body, []byte{'\n'}), []byte{'\n'})
	if len(rows) != int(item.Concurrency) {
		return
	}
	seen := map[int]bool{}
	s, f, sum := 0, 0, int64(0)
	measured := true
	for _, raw := range rows {
		var w workerEvidence
		if json.Unmarshal(raw, &w) != nil || w.Index == nil || *w.Index < 0 || *w.Index >= int(item.Concurrency) || seen[*w.Index] ||
			w.Arm != item.Arm || w.Cache != item.Cache || w.Concurrency != int(item.Concurrency) || w.Repetition != int(item.Repetition) {
			return
		}
		seen[*w.Index] = true
		switch w.Status {
		case "succeeded":
			s++
		case "failed":
			f++
		default:
			return
		}
		ns := w.duration()
		if ns == nil || *ns > math.MaxInt64-sum {
			measured = false
		} else {
			sum += *ns
		}
	}
	success, failed = &s, &f
	if measured {
		ms := sum / int64(time.Millisecond)
		latency = &ms
	}
	return
}
