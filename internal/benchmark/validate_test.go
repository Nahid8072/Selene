package benchmark

import "testing"

func TestRejectsConcurrencyOutsideLaptopSet(t *testing.T) {
	err := admit(configRow{conc: []int32{1, 5, 10, 100}})
	if err == nil || err.Code != ConcurrencyNotAdmitted {
		t.Fatalf("%v", err)
	}
	if err := admit(configRow{conc: []int32{1, 5, 10}}); err != nil {
		t.Fatal(err)
	}
}

func TestRejectsResourceLimits(t *testing.T) {
	n := int32(1)
	err := admit(configRow{conc: []int32{1}, cpu: &n})
	if err == nil || err.Code != InvalidRequestBody {
		t.Fatalf("%v", err)
	}
}

func TestCreateBodyRejectsBadSHA(t *testing.T) {
	_, err := parseCreate([]byte(`{"configuration_id":"c","dataset_id":"d","commit_sha":"main"}`))
	if err == nil || err.Code != InvalidCommitSHA {
		t.Fatalf("%v", err)
	}
}

func TestColdTotalNeedsBothParts(t *testing.T) {
	if coldTotal(10, 0) != nil {
		t.Fatal("missing workspace time")
	}
	got := coldTotal(10, 5)
	if got == nil || *got != 15 {
		t.Fatalf("%v", got)
	}
}

func coldTotal(population, batch int64) *int64 {
	if population <= 0 || batch <= 0 {
		return nil
	}
	n := population + batch
	return &n
}

func TestTokenMismatch(t *testing.T) {
	if tokenEqual("a", "b") {
		t.Fatal("tokens matched")
	}
	if !tokenEqual("same", "same") {
		t.Fatal("token rejected")
	}
}
