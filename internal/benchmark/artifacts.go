package benchmark

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
)

func atomicWrite(dir, name string, body []byte) error {
	tmp := filepath.Join(dir, name+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	if _, err := f.Write(body); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return err
	}

	return syncDirectory(dir)
}

func stageBatch(dir string, body []byte, meta stageMeta) (string, error) {
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])
	meta.Hash = hash
	meta.Length = len(body)
	raw, err := json.Marshal(meta)
	if err != nil {
		return "", err
	}
	if err := atomicWrite(dir, "staged-batch", body); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "staged-hash"), []byte(hash), 0o640); err != nil {
		return "", err
	}
	if err := atomicWrite(dir, "staged-meta.json", raw); err != nil {
		return "", err
	}
	return hash, nil
}

type stageMeta struct {
	Arm         string `json:"arm"`
	Cache       string `json:"cache_state"`
	Concurrency int    `json:"concurrency"`
	Repetition  int    `json:"repetition"`
	Hash        string `json:"hash"`
	Length      int    `json:"length"`
	Offset      int64  `json:"offset"`
}

func appendVerified(artifactDir, runtimeDir string, body []byte, hash string) error {
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != hash {
		return errGit
	}
	path := filepath.Join(artifactDir, "workers.jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return err
	}
	if _, err := f.Write(body); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}

	return syncDirectory(artifactDir)
}

func repairBatch(artifactDir, runtimeDir string) (string, stageMeta, error) {
	var meta stageMeta
	rawMeta, err := os.ReadFile(filepath.Join(runtimeDir, "staged-meta.json"))
	if err != nil {
		return "none", meta, nil
	}
	if err := json.Unmarshal(rawMeta, &meta); err != nil {
		return "fail", meta, err
	}
	body, err := os.ReadFile(filepath.Join(runtimeDir, "staged-batch"))
	if err != nil {
		return "fail", meta, err
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != meta.Hash || len(body) != meta.Length {
		return "fail", meta, errGit
	}
	path := filepath.Join(artifactDir, "workers.jsonl")
	raw, _ := os.ReadFile(path)
	offset := meta.Offset
	if offset < 0 || offset > int64(len(raw)) {
		return "fail", meta, errGit
	}
	tail := raw[offset:]
	if int64(len(raw)) == offset {
		return "pending", meta, nil
	}
	if bytesEqual(tail, body) {
		return "insert", meta, nil
	}
	if err := os.Truncate(path, offset); err != nil && !os.IsNotExist(err) {
		return "fail", meta, err
	}
	return "truncate", meta, nil
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sha256Sum(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func intToString(n int) string {
	return jsonNumber(n)
}

func jsonNumber(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
