package listen

import "testing"

func TestValidate(t *testing.T) {
	got, err := Validate("127.0.0.1:8080")
	if err != nil {
		t.Fatal(err)
	}
	if got != "127.0.0.1:8080" {
		t.Fatalf("addr = %s", got)
	}

	for _, addr := range []string{"0.0.0.0:8081", "localhost:8080", "[::1]:8080", ":8080", "127.0.0.1", "127.0.0.1:0", "127.0.0.1:65536"} {
		if _, err := Validate(addr); err == nil {
			t.Fatalf("Validate(%q) succeeded", addr)
		}
	}
}
