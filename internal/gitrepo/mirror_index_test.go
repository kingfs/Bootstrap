package gitrepo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMirrorIndexReadOnlyAndRoundTrip(t *testing.T) {
	root := t.TempDir()
	if _, err := LoadMirrorIndex(context.Background(), root); !errors.Is(err, ErrNoMirrorIndex) {
		t.Fatalf("missing mirror index: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".bootstrap")); !os.IsNotExist(err) {
		t.Fatal("read created mirror index directory")
	}
	entries := []MirrorStatus{{
		Path:          filepath.Join(root, "github.com", "team", "repo.git"),
		Origin:        "https://github.com/team/repo.git",
		DefaultBranch: "main",
		Refs:          7,
	}}
	if err := SaveMirrorIndex(context.Background(), root, entries); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".bootstrap", "mirrors.db")); err != nil {
		t.Fatalf("mirrors.db not created: %v", err)
	}
	before, _ := os.Stat(mirrorIndexPath(root))
	got, err := LoadMirrorIndex(context.Background(), root)
	if err != nil || len(got) != 1 {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if got[0].Path != entries[0].Path || got[0].Origin != entries[0].Origin ||
		got[0].DefaultBranch != entries[0].DefaultBranch || got[0].Refs != entries[0].Refs {
		t.Fatalf("round trip entry = %+v, want %+v", got[0], entries[0])
	}
	after, _ := os.Stat(mirrorIndexPath(root))
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("read modified mirror index")
	}
	if err := SaveMirrorIndex(context.Background(), root, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadMirrorIndex(context.Background(), root); err != nil || len(got) != 0 {
		t.Fatalf("empty mirror index: %v %v", got, err)
	}
}
