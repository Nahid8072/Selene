package gittransport

import (
	"os/exec"
	"strings"
	"testing"
)

func TestRefParity(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	names := []string{
		"refs/heads/main",
		"refs/heads/feature/x",
		"refs/tags/v1",
		"refs/heads/-main",
		"HEAD",
		"refs/heads/main.lock",
		"refs/heads/a..b",
		"refs/heads/a.lock",
		"refs/heads/has space",
		"refs/heads/@{1}",
		"@",
		"refs/heads/foo\\bar",
		"refs/heads/.hidden",
		"refs/heads/foo/",
	}
	for _, name := range names {
		cmd := exec.Command("git", "check-ref-format", name)
		want := cmd.Run() == nil
		if got := ValidRef(name); got != want {
			t.Fatalf("ValidRef(%q) = %v, git = %v", name, got, want)
		}
	}
}

func TestRequestFraming(t *testing.T) {
	adv := &Advertisement{
		Format:       "sha1",
		Capabilities: map[string]string{"side-band-64k": "", "ofs-delta": "", "thin-pack": ""},
		Refs:         []Ref{{Name: "refs/heads/main", ID: "0123456789abcdef0123456789abcdef01234567"}},
	}
	body, err := buildRequest(adv, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytesContains(body, "0000") || !bytesContains(body, "0009done\n") {
		t.Fatalf("initial body = %q", body)
	}
	if bytesContains(body, "agent=") || bytesContains(body, "include-tag") || bytesContains(body, "side-band ") {
		t.Fatalf("unexpected capability in %q", body)
	}
	adv.Capabilities["agent"] = "git/2.43.0"
	body, err = buildRequest(adv, []string{"abcdefabcdefabcdefabcdefabcdefabcdefabcd"})
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	flush := strings.Index(text, "0000")
	have := strings.Index(text, "have ")
	done := strings.Index(text, "0009done\n")
	if flush < 0 || have < flush || done < have {
		t.Fatalf("incremental order = %q", text)
	}
	if !strings.Contains(text, "agent=selene") {
		t.Fatal("missing agent")
	}
}

func TestPinnedRequestWantsOnlyTheCommit(t *testing.T) {
	pin := "0123456789abcdef0123456789abcdef01234567"
	other := "abcdefabcdefabcdefabcdefabcdefabcdefabcd"
	adv := &Advertisement{
		Format: "sha1",
		Refs: []Ref{
			{Name: "refs/heads/main", ID: pin},
			{Name: "refs/heads/other", ID: other},
		},
	}
	body, err := buildPinnedRequest(adv, pin, nil)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if strings.Count(text, "want ") != 1 || !strings.Contains(text, "want "+pin) || strings.Contains(text, other) {
		t.Fatalf("body = %q", text)
	}
	if _, err := buildPinnedRequest(adv, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", nil); err == nil {
		t.Fatal("unadvertised pin was accepted")
	}
}

func bytesContains(b []byte, s string) bool { return strings.Contains(string(b), s) }
