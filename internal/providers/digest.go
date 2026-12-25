package providers

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func hashValue(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// DependencyDigest binds a verification proof to operation, test and the
// actual bytes of every watched file. It uses the same canonical algorithm as
// the core engine's builder so a proof fact can be checked against a rule.
func DependencyDigest(root, operation, test string, paths []string) (string, error) {
	if root == "" || operation == "" || test == "" || len(paths) == 0 {
		return "", fmt.Errorf("incomplete proof scope")
	}
	paths = slices.Clone(paths)
	slices.Sort(paths)
	parts := []string{operation, test}
	for _, p := range slices.Compact(paths) {
		if !filepath.IsLocal(p) || filepath.ToSlash(filepath.Clean(p)) != p || strings.ContainsAny(p, "\\:") {
			return "", fmt.Errorf("unsafe dependency")
		}
		path := root
		for _, part := range strings.Split(p, "/") {
			path = filepath.Join(path, part)
			info, err := os.Lstat(path)
			if err != nil || info.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("unavailable dependency")
			}
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 32<<20 {
			return "", fmt.Errorf("unavailable dependency")
		}
		file, err := os.Open(path)
		if err != nil {
			return "", err
		}
		hash := sha256.New()
		n, copyErr := io.Copy(hash, io.LimitReader(file, (32<<20)+1))
		_ = file.Close()
		if copyErr != nil || n != info.Size() {
			return "", fmt.Errorf("unstable dependency")
		}
		parts = append(parts, p, fmt.Sprintf("%x", hash.Sum(nil)))
	}
	return hashValue(parts), nil
}
