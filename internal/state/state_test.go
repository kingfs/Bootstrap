package state

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMissingReturnsEmpty(t *testing.T) {
	s := NewStore(filepath.Join(t.TempDir(), "state.yaml"))
	st, err := s.Load()
	if err != nil {
		t.Fatalf("Load on missing file should not fail: %v", err)
	}
	if st.Version != 1 || st.Installed == nil {
		t.Errorf("unexpected empty state: %+v", st)
	}
}

func TestSaveIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.yaml")
	s := NewStore(path)
	st := New()
	st.Installed["go"] = Record{ID: "go", Version: "1.26.9", Via: "manager:g"}

	changed, err := s.Save(st)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if !changed {
		t.Fatal("first save must write")
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}

	changed, err = s.Save(st)
	if err != nil {
		t.Fatalf("Save again: %v", err)
	}
	if changed {
		t.Error("saving identical state must be a no-op")
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !before.ModTime().Equal(after.ModTime()) {
		t.Error("no-op save touched the file (mtime changed)")
	}

	st.Installed["go"] = Record{ID: "go", Version: "1.27.0", Via: "manager:g"}
	changed, err = s.Save(st)
	if err != nil {
		t.Fatalf("Save changed: %v", err)
	}
	if !changed {
		t.Error("changed state must write")
	}
}

func TestRecordInstall(t *testing.T) {
	s := NewStore(filepath.Join(t.TempDir(), "state.yaml"))
	if err := s.RecordInstall(Record{ID: "go", Version: "1.26.9", Via: "manager:g"}); err != nil {
		t.Fatalf("RecordInstall: %v", err)
	}
	st, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	rec, ok := st.Installed["go"]
	if !ok {
		t.Fatalf("record missing: %+v", st.Installed)
	}
	if rec.At.IsZero() {
		t.Error("timestamp should be filled in automatically")
	}
}

func TestSaveWithoutPathIsMemoryOnly(t *testing.T) {
	s := NewStore("")
	st := New()
	changed, err := s.Save(st)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if !changed {
		t.Fatal("first in-memory save must report a change")
	}
	changed, err = s.Save(st)
	if err != nil {
		t.Fatalf("Save again: %v", err)
	}
	if changed {
		t.Error("saving identical in-memory state must be a no-op")
	}
}
