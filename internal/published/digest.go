package published

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
)

// Digest is over the members of a snapshot and what identifies its types. Two
// snapshots with the same one are the same to a user, though the manifest has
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
	return hex.EncodeToString(all.Sum(nil))[:40], nil
}

func exists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}
