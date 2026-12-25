package publish

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

type checkpoint struct {
	InputRows int            `json:"input_rows"`
	NextIndex map[string]int `json:"next_index"`
}

func TestLocalDirUploadRoundTrip(t *testing.T) {
	srcDir := t.TempDir()
	root := t.TempDir()

	src := filepath.Join(srcDir, "part-000.parquet")
	want := []byte("fake parquet bytes")
	if err := os.WriteFile(src, want, 0o644); err != nil {
		t.Fatalf("write source file: %v", err)
	}

	u := NewLocalDir(root)
	if err := u.Upload(context.Background(), "06/part-000.parquet", src); err != nil {
		t.Fatalf("Upload: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(root, "06", "part-000.parquet"))
	if err != nil {
		t.Fatalf("read uploaded file: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("uploaded content = %q, want %q", got, want)
	}
}

func TestLocalDirUploadCreatesNestedDirs(t *testing.T) {
	srcDir := t.TempDir()
	root := t.TempDir()

	src := filepath.Join(srcDir, "part-000.parquet")
	if err := os.WriteFile(src, []byte("x"), 0o644); err != nil {
		t.Fatalf("write source file: %v", err)
	}

	u := NewLocalDir(root)
	key := "2019/01/part-004.parquet"
	if err := u.Upload(context.Background(), key, src); err != nil {
		t.Fatalf("Upload: %v", err)
	}

	dst := filepath.Join(root, "2019", "01", "part-004.parquet")
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("expected nested file at %s: %v", dst, err)
	}
}

func TestLocalDirJSONRoundTrip(t *testing.T) {
	root := t.TempDir()
	u := NewLocalDir(root)

	want := checkpoint{InputRows: 40_000_000, NextIndex: map[string]int{"06": 3, "07": 1}}
	if err := u.PutJSON(context.Background(), "checkpoint.json", want); err != nil {
		t.Fatalf("PutJSON: %v", err)
	}

	var got checkpoint
	ok, err := u.GetJSON(context.Background(), "checkpoint.json", &got)
	if err != nil {
		t.Fatalf("GetJSON: %v", err)
	}
	if !ok {
		t.Fatal("GetJSON: got ok=false, want true")
	}
	if got.InputRows != want.InputRows || got.NextIndex["06"] != 3 || got.NextIndex["07"] != 1 {
		t.Fatalf("GetJSON round-trip = %+v, want %+v", got, want)
	}
}

func TestLocalDirGetJSONMissingKeyReturnsFalseNoError(t *testing.T) {
	root := t.TempDir()
	u := NewLocalDir(root)

	var got checkpoint
	ok, err := u.GetJSON(context.Background(), "no-such-checkpoint.json", &got)
	if err != nil {
		t.Fatalf("GetJSON on missing key returned error: %v", err)
	}
	if ok {
		t.Fatal("GetJSON on missing key: got ok=true, want false")
	}
}

func TestLocalDirUploadRejectsKeyEscapingRoot(t *testing.T) {
	srcDir := t.TempDir()
	root := t.TempDir()

	src := filepath.Join(srcDir, "part-000.parquet")
	if err := os.WriteFile(src, []byte("x"), 0o644); err != nil {
		t.Fatalf("write source file: %v", err)
	}

	key := "../../etc/passwd"
	err := NewLocalDir(root).Upload(context.Background(), key, src)
	if err == nil {
		t.Fatalf("Upload with traversing key %q: got nil error, want error", key)
	}

	// The guard must reject before anything is created: root stays exactly
	// as it started, and the path the key would have resolved to (root
	// joined with the key, the same way filepath.Join would clean it) was
	// never written.
	entries, rdErr := os.ReadDir(root)
	if rdErr != nil {
		t.Fatalf("read root: %v", rdErr)
	}
	if len(entries) != 0 {
		t.Fatalf("expected root to stay empty, found: %v", entries)
	}
	escaped := filepath.Join(root, filepath.FromSlash(key))
	if _, statErr := os.Stat(escaped); !os.IsNotExist(statErr) {
		t.Fatalf("expected nothing written at %s, stat returned: %v", escaped, statErr)
	}
}

func TestLocalDirPutJSONRejectsKeyEscapingRoot(t *testing.T) {
	root := t.TempDir()

	key := "../outside.json"
	err := NewLocalDir(root).PutJSON(context.Background(), key, checkpoint{InputRows: 1})
	if err == nil {
		t.Fatalf("PutJSON with traversing key %q: got nil error, want error", key)
	}

	entries, rdErr := os.ReadDir(root)
	if rdErr != nil {
		t.Fatalf("read root: %v", rdErr)
	}
	if len(entries) != 0 {
		t.Fatalf("expected root to stay empty, found: %v", entries)
	}
	escaped := filepath.Join(root, filepath.FromSlash(key))
	if _, statErr := os.Stat(escaped); !os.IsNotExist(statErr) {
		t.Fatalf("expected nothing written at %s, stat returned: %v", escaped, statErr)
	}
}

// TestLocalDirUploadOrdinaryNestedKeyStillWorks guards against a traversal
// check that is broad enough to reject every multi-segment key: an ordinary
// nested key with no ".." segment must still round-trip.
func TestLocalDirUploadOrdinaryNestedKeyStillWorks(t *testing.T) {
	srcDir := t.TempDir()
	root := t.TempDir()

	src := filepath.Join(srcDir, "part-000.parquet")
	want := []byte("ordinary nested key content")
	if err := os.WriteFile(src, want, 0o644); err != nil {
		t.Fatalf("write source file: %v", err)
	}

	key := "2020/06/part-002.parquet"
	if err := NewLocalDir(root).Upload(context.Background(), key, src); err != nil {
		t.Fatalf("Upload with ordinary nested key %q: %v", key, err)
	}

	got, err := os.ReadFile(filepath.Join(root, "2020", "06", "part-002.parquet"))
	if err != nil {
		t.Fatalf("read uploaded file: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("uploaded content = %q, want %q", got, want)
	}
}

func TestLocalDirPutJSONCreatesNestedDirs(t *testing.T) {
	root := t.TempDir()
	u := NewLocalDir(root)

	key := "manifests/2019/manifest.json"
	if err := u.PutJSON(context.Background(), key, checkpoint{InputRows: 1}); err != nil {
		t.Fatalf("PutJSON: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "manifests", "2019", "manifest.json")); err != nil {
		t.Fatalf("expected nested manifest file: %v", err)
	}
}
