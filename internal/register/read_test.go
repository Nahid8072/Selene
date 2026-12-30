package register

import "testing"

func TestPublicRemoteStripsUserinfo(t *testing.T) {
	if got := publicRemote("https://user:super-secret-token@example.com/a.git"); got != "https://example.com/a.git" {
		t.Fatalf("stripped = %q", got)
	}
	if got := publicRemote("https://example.com/a.git"); got != "https://example.com/a.git" {
		t.Fatalf("plain = %q", got)
	}
	if got := publicRemote("not a url"); got != "" {
		t.Fatalf("rejected = %q", got)
	}
}

func TestPageBounds(t *testing.T) {
	page, size, err := pageBounds("", "")
	if err != nil || page != 1 || size != 20 {
		t.Fatalf("default = %d %d %v", page, size, err)
	}
	if _, _, err := pageBounds("0", ""); err == nil || err.Code != PageOutOfRange {
		t.Fatalf("page = %v", err)
	}
	if _, _, err := pageBounds("1", "101"); err == nil || err.Code != PageOutOfRange {
		t.Fatalf("size = %v", err)
	}
}
