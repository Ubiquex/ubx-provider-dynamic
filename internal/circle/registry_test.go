package circle

import (
	"archive/zip"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/config"
	"github.com/ubiquex/ubx-provider-dynamic/internal/snapshot"
)

// TestRegistry takes a few types through the circle with the schemas that AWS
// has today. The published snapshot is from before the generator kept which
// properties are never shown again and which operations a type has, so it can't
// say whether the provider and the stand-in use that. This one can, and it
// goes the whole way: the registry's zip, a snapshot, the binary.
func TestRegistry(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		zw := zip.NewWriter(w)
		if err := zw.AddFS(os.DirFS("../cloudformation/testdata/registry")); err != nil {
			t.Error(err)
		}
		zw.Close()
	}))
	defer srv.Close()
	member, _, level, err := snapshot.GenerateCloudFormationMember("aws", srv.URL, snapshot.ModeResource, config.Provider{BaseURL: "https://cloudcontrolapi.us-east-1.amazonaws.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := snapshot.AssembleGroup("aws", nil, map[string]*snapshot.MemberSnapshot{"aws": member}, map[string]snapshot.ChangeLevel{"aws": level}, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := snapshot.SaveSplit(dir, snap); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "provider")
	if out, err := exec.Command("go", "build", "-o", binary, "github.com/ubiquex/ubx-provider-dynamic/cmd/ubx-provider-dynamic").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	s, err := Open(binary, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	want := map[string]Result{
		"aws_app_stream_directory_config":                 {Step: Finished},
		"aws_backup_gateway_hypervisor":                   {Step: Finished},
		"aws_code_build_source_credential":                {Step: Finished},
		"aws_directory_service_simple_ad":                 {Step: Finished},
		"aws_global_accelerator_cross_account_attachment": {Step: Finished},
		"aws_io_t_thing":                                  {Step: Finished},
		"aws_omics_configuration":                         {Step: Changing, Reason: NoChange},
	}
	for _, full := range []bool{false, true} {
		for _, line := range compare(want, s.Run(Options{Full: full})) {
			t.Errorf("with everything set: %v. %s", full, line)
		}
	}
}
