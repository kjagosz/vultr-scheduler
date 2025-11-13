package boltstore

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kjagosz/vultr-scheduler/internal/domain"
)

func TestBoltStoreCRUD(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close(); _ = os.Remove(path) })

	s := domain.Schedule{InstanceID: "i-1", Label: "lbl", Region: "ams", Plan: "v1", Hostname: "host", TimeZone: "Europe/Warsaw", Enabled: true, SnapPrefix: domain.MakeSnapPrefix("i-1"), Windows: []domain.Window{{Days: "1-5", Start: "08:00", End: "20:00"}}, Action: domain.SleepStop}
	if err := st.Save(nil, s); err != nil {
		t.Fatalf("save: %v", err)
	}

	got, err := st.Get(nil, "i-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.InstanceID != "i-1" || got.Label != "lbl" {
		t.Fatalf("unexpected get: %+v", got)
	}

	list, err := st.ListAll(nil)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1, got %d", len(list))
	}

	if err := st.Delete(nil, "i-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := st.Get(nil, "i-1"); err == nil {
		t.Fatalf("expected not found after delete")
	}
}
