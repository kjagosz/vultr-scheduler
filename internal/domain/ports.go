package domain

import (
	"context"
	"net/http"
	"time"
)

// Store is a persistence port for schedules.
type Store interface {
	Save(ctx context.Context, s Schedule) error
	Get(ctx context.Context, id string) (Schedule, error)
	Delete(ctx context.Context, id string) error
	// ListAll returns raw schedules as stored, without consolidation logic.
	ListAll(ctx context.Context) ([]Schedule, error)
	Close() error
}

// Cloud is a minimal cloud provider abstraction used by scheduler and API.
type Cloud interface {
	// Instances
	ListInstances(ctx context.Context) ([]Instance, error)
	GetInstance(ctx context.Context, id string) (Instance, error)
	StartInstance(ctx context.Context, id string) error
	HaltInstance(ctx context.Context, id string) error
	DeleteInstance(ctx context.Context, id string) error
	CreateInstanceFromSnapshot(ctx context.Context, snap Snapshot, plan, region, label, hostname string) (Instance, error)

	// Snapshots
	ListSnapshots(ctx context.Context) ([]Snapshot, error)
	CreateSnapshot(ctx context.Context, instanceID, description string) (Snapshot, error)
	DeleteSnapshot(ctx context.Context, id string) error
}

// Instance is a normalized view of a VM instance.
type Instance struct {
	ID         string
	Label      string
	Region     string
	Plan       string
	Hostname   string
	Status     string // normalized: active|stopped|snapshot|locked|pending|installing|rebuilding|absent|error|...
	SnapshotID string
}

// Snapshot describes a VM snapshot.
type Snapshot struct {
	ID          string
	Description string
	DateCreated string // RFC3339 or Vultr-like timestamps
}

// Notifier posts informational messages to a channel (e.g., ntfy).
type Notifier interface {
	Notify(level, msg string)
}

// Metrics provides app metrics.
type Metrics interface {
	IncAction(action string)
	ObserveSnapshotDuration(seconds float64)
	IncError(where string)
	Handler() http.Handler // prometheus HTTP handler
}

// Clock helps to test time-dependent logic.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// Logger is a thin leveled logging interface.
type Logger interface {
	Infof(format string, args ...interface{})
	Warnf(format string, args ...interface{})
	Errorf(format string, args ...interface{})
}
