package gittransport

import (
	"fmt"
	"io"
	"strings"
)

type pkt struct {
	flush   bool
	payload []byte
}

func readPkt(r io.Reader) (pkt, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		if err == io.EOF {
			return pkt{}, io.EOF
		}
		return pkt{}, fail(UpstreamUnavailable)
	}
	if hdr == [4]byte{'0', '0', '0', '0'} {
		return pkt{flush: true}, nil
	}
	n, err := strconvParseHex(hdr[:])
	if err != nil || n < 4 || n > MaxPktLine {
		return pkt{}, fail(UpstreamUnavailable)
	}
	payload := make([]byte, n-4)
	if _, err := io.ReadFull(r, payload); err != nil {
		return pkt{}, fail(UpstreamUnavailable)
	}
	return pkt{payload: payload}, nil
}

func strconvParseHex(b []byte) (int, error) {
	var out int
	for _, c := range b {
		out <<= 4
		switch {
		case c >= '0' && c <= '9':
			out += int(c - '0')
		case c >= 'a' && c <= 'f':
			out += int(c-'a') + 10
		default:
			return 0, fmt.Errorf("bad")
		}
	}
	return out, nil
}

func writePkt(w io.Writer, payload string) error {
	n := len(payload) + 4
	if n > MaxPktLine {
		return fail(UpstreamUnavailable)
	}
	if _, err := fmt.Fprintf(w, "%04x%s", n, payload); err != nil {
		return fail(UpstreamUnavailable)
	}
	return nil
}

func trimLF(b []byte) string {
	return strings.TrimSuffix(string(b), "\n")
}
