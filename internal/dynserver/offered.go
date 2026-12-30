package dynserver

import (
	"fmt"
	"strings"

	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
)

// NotOffered says why a type can't be offered, or "". ubx makes a thing, sees
// that it is still as it was, and takes it away. Without a delete it would say
// that something is gone which is still there.
func NotOffered(res resourcemap.Resource) string {
	var lacks []string
	if res.CreateOperation == nil {
		lacks = append(lacks, "create")
	}
	if res.ReadOperation == nil {
		lacks = append(lacks, "read")
	}
	if res.DeleteOperation == nil {
		lacks = append(lacks, "delete")
	}
	if len(lacks) == 0 {
		return ""
	}
	return fmt.Sprintf("the API has no way to %s it", strings.Join(lacks, " or "))
}
