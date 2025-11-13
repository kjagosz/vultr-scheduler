package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kjagosz/vultr-scheduler/internal/domain"
)

type fakeStore struct{ m map[string]domain.Schedule }

func (f *fakeStore) Save(ctx context.Context, s domain.Schedule) error {
	if f.m == nil {
		f.m = map[string]domain.Schedule{}
	}
	f.m[s.InstanceID] = s
	return nil
}
func (f *fakeStore) Get(ctx context.Context, id string) (domain.Schedule, error) { return f.m[id], nil }
func (f *fakeStore) Delete(ctx context.Context, id string) error                 { delete(f.m, id); return nil }
func (f *fakeStore) ListAll(ctx context.Context) ([]domain.Schedule, error) {
	out := make([]domain.Schedule, 0, len(f.m))
	for _, v := range f.m {
		out = append(out, v)
	}
	return out, nil
}
func (f *fakeStore) Close() error { return nil }

type fakeCloud struct{ inst []domain.Instance }

func (c *fakeCloud) ListInstances(ctx context.Context) ([]domain.Instance, error) { return c.inst, nil }
func (c *fakeCloud) GetInstance(ctx context.Context, id string) (domain.Instance, error) {
	for _, i := range c.inst {
		if i.ID == id {
			return i, nil
		}
	}
	return domain.Instance{}, nil
}
func (c *fakeCloud) StartInstance(ctx context.Context, id string) error  { return nil }
func (c *fakeCloud) HaltInstance(ctx context.Context, id string) error   { return nil }
func (c *fakeCloud) DeleteInstance(ctx context.Context, id string) error { return nil }
func (c *fakeCloud) CreateInstanceFromSnapshot(ctx context.Context, snap domain.Snapshot, plan, region, label, hostname string) (domain.Instance, error) {
	return domain.Instance{}, nil
}
func (c *fakeCloud) ListSnapshots(ctx context.Context) ([]domain.Snapshot, error) { return nil, nil }
func (c *fakeCloud) CreateSnapshot(ctx context.Context, instanceID, description string) (domain.Snapshot, error) {
	return domain.Snapshot{}, nil
}
func (c *fakeCloud) DeleteSnapshot(ctx context.Context, id string) error { return nil }

type fakeLogger struct{}

func (fakeLogger) Infof(string, ...interface{})  {}
func (fakeLogger) Warnf(string, ...interface{})  {}
func (fakeLogger) Errorf(string, ...interface{}) {}

type fakeMetrics struct{}

func (fakeMetrics) IncError(string) {}

func TestExportImport(t *testing.T) {
	st := &fakeStore{}
	cl := &fakeCloud{}
	api := New(cl, st, nil, fakeLogger{}, fakeMetrics{}, nil, "", "", "")
	hs := api.Routes()

	// Import
	body, _ := json.Marshal([]domain.Schedule{{InstanceID: "i-1", TimeZone: "UTC", Windows: []domain.Window{{Days: "*", Start: "08:00", End: "10:00"}}}})
	req := httptest.NewRequest(http.MethodPost, "/config/import", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	hs.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("import status=%d", rec.Code)
	}

	// Export
	req2 := httptest.NewRequest(http.MethodGet, "/config/export", nil)
	rec2 := httptest.NewRecorder()
	hs.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("export status=%d", rec2.Code)
	}
	var out []domain.Schedule
	if err := json.Unmarshal(rec2.Body.Bytes(), &out); err != nil {
		t.Fatalf("export json: %v", err)
	}
	if len(out) != 1 || out[0].InstanceID != "i-1" {
		t.Fatalf("unexpected export: %+v", out)
	}
}

func TestStatus(t *testing.T) {
	st := &fakeStore{m: map[string]domain.Schedule{"i-1": {InstanceID: "i-1", TimeZone: "UTC", Windows: []domain.Window{{Days: "*", Start: "00:00", End: "23:59"}}}}}
	cl := &fakeCloud{inst: []domain.Instance{{ID: "i-1", Status: "active"}}}
	api := New(cl, st, nil, fakeLogger{}, fakeMetrics{}, nil, "", "", "")
	hs := api.Routes()

	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	rec := httptest.NewRecorder()
	hs.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status code=%d", rec.Code)
	}
	// Ensure JSON array
	if !bytes.HasPrefix(rec.Body.Bytes(), []byte("[")) {
		t.Fatalf("expected JSON array, got %s", rec.Body.Bytes())
	}
}
