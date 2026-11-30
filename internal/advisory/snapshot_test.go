package advisory

import (
	"archive/zip"
	"bytes"
	"context"
	"testing"
)

func TestInstallSnapshotIndexesPackageSpecificRangesOffline(t *testing.T) {
	const record = `{"id":"OSV-JOIN","affected":[
	  {"package":{"ecosystem":"Go","name":"example.com/one"},"ranges":[{"type":"SEMVER","events":[
	    {"introduced":"1.0.0"},{"fixed":"1.2.0"},{"introduced":"2.0.0"},{"last_affected":"2.0.1"}]}]},
	  {"package":{"ecosystem":"Go","name":"example.com/two"},"versions":["1.5.0"]}]}`
	dir := t.TempDir()
	archive := func(record string) *zip.Reader {
		var archiveBytes bytes.Buffer
		w := zip.NewWriter(&archiveBytes)
		out, err := w.Create("OSV-JOIN.json")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := out.Write([]byte(record)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		r, err := zip.NewReader(bytes.NewReader(archiveBytes.Bytes()), int64(archiveBytes.Len()))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	ctx := context.Background()
	if err := installSnapshot(ctx, dir, "Go", archive(record)); err != nil {
		t.Fatal(err)
	}
	if err := installSnapshot(ctx, dir, "Go", archive(`{"broken"`)); err == nil {
		t.Fatal("malformed refresh should fail")
	}
	c := New(Options{OfflineDBPath: dir})
	for _, tt := range []struct {
		name, version string
		want          int
	}{
		{"example.com/one", "v1.1.0", 1},
		{"example.com/one", "v1.5.0", 0},
		{"example.com/one", "v2.0.1", 1},
		{"example.com/one", "v2.0.2", 0},
		{"example.com/two", "v1.1.0", 0},
		{"example.com/two", "1.5.0", 1},
	} {
		if got, err := c.QueryFor(ctx, "Go", tt.name, tt.version); err != nil || len(got) != tt.want {
			t.Errorf("QueryFor(%s, %s) = %v, %v, want %d results", tt.name, tt.version, got, err, tt.want)
		}
	}
	if got := c.Status(); got.Mode != "offline" || got.Count != 1 || got.UpdatedAt.IsZero() {
		t.Errorf("unexpected indexed snapshot status: %+v", got)
	}
}
