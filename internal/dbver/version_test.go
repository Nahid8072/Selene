package dbver

import "testing"

func TestMajor(t *testing.T) {
	if err := Accept(160015); err != nil {
		t.Fatal(err)
	}
	if err := Accept(160000); err != nil {
		t.Fatal(err)
	}
	for _, num := range []int{150001, 170000, 180004, 0} {
		if err := Accept(num); err == nil {
			t.Fatalf("Accept(%d) succeeded", num)
		}
	}
}
