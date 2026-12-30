package gittransport

import "strings"

// ValidRef matches git check-ref-format without --allow-onelevel, --normalize,
// or --branch. Exact HEAD is not valid here; the advertisement handles it apart.
func ValidRef(name string) bool {
	if name == "" || name == "@" || strings.Contains(name, "..") || strings.Contains(name, "@{") || strings.Contains(name, `\`) {
		return false
	}
	if strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.Contains(name, "//") || strings.HasSuffix(name, ".") {
		return false
	}
	if !strings.Contains(name, "/") {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c < 0x20 || c == 0x7f || c == ' ' || c == '~' || c == '^' || c == ':' || c == '?' || c == '*' || c == '[' {
			return false
		}
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func namespaceConflict(names []string) bool {
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[i] == names[j] {
				return true
			}
			if strings.HasPrefix(names[j], names[i]+"/") || strings.HasPrefix(names[i], names[j]+"/") {
				return true
			}
		}
	}
	return false
}

func validOID(id, format string) bool {
	width := 40
	if format == "sha256" {
		width = 64
	}
	if len(id) != width {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
