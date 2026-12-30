package register

import (
	"strings"
	"unicode"
)

func normalizeName(raw string) (string, *Error) {
	trimmed := strings.TrimFunc(raw, unicode.IsSpace)
	count := 0
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return "", failCode(InvalidRepositoryName)
		}
		count++
	}
	if count < 1 || count > 128 {
		return "", failCode(InvalidRepositoryName)
	}
	return trimmed, nil
}
