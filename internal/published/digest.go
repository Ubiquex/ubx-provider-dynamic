package published

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
)

// Digest is over the members of a snapshot, what identifies its types and what it
// needs. Two snapshots with the same one are the same to a user, though the manifest has
// another version and another binary that made it.
func Digest(dir string) (string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "members", "*.json"))
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", fmt.Errorf("%s has no members", dir)
	}
	if identity := filepath.Join(dir, "identity.json"); exists(identity) { // one from before UBI-399 has none for Google
		files = append(files, identity)
	}
	slices.Sort(files)
	all := sha256.New()
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			return "", err
		}
		one := sha256.New()
		_, err = io.Copy(one, f)
		f.Close()
		if err != nil {
			return "", err
		}
		fmt.Fprintf(all, "%x %s\n", one.Sum(nil), filepath.Base(name))
	}
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return "", err
	}
	var manifest struct{ Needs json.RawMessage }
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", fmt.Errorf("the manifest of %s: %w", dir, err)
	}
	if manifest.Needs != nil { // one from before UBI-399 has none
		var needs bytes.Buffer
		if err := json.Compact(&needs, manifest.Needs); err != nil {
			return "", err
		}
		fmt.Fprintf(all, "%x needs\n", sha256.Sum256(needs.Bytes()))
	}
	return hex.EncodeToString(all.Sum(nil))[:40], nil
}

func exists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}
