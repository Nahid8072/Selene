package config

import (
	"strings"
	"testing"
)

func TestValidateDatabaseURL(t *testing.T) {
	if err := ValidateDatabaseURL("postgres://selene@127.0.0.1:5432/selene?sslmode=disable"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateDatabaseURL("postgresql://selene@localhost/selene"); err != nil {
		t.Fatal(err)
	}

	secret := "super-secret-value"
	err := ValidateDatabaseURL("postgres://selene:" + secret + "@10.1.2.3:5432/selene")
	if err == nil {
		t.Fatal("non-loopback url was accepted")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "10.1.2.3") {
		t.Fatalf("error leaked target details: %s", err)
	}

	if err := ValidateDatabaseURL("postgres://selene@[::1]:5432/selene"); err == nil {
		t.Fatal("ipv6 literal was accepted")
	}
	if err := ValidateDatabaseURL("http://127.0.0.1/selene"); err == nil {
		t.Fatal("non-postgres scheme was accepted")
	}
}
