package vultrcloud

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/kjagosz/vultr-scheduler/internal/domain"

	"github.com/vultr/govultr/v3"
	"golang.org/x/oauth2"
)

// Client implements domain.Cloud using github.com/vultr/govultr/v3
// It wraps a govultr.Client and normalizes types/statuses for the app.
type Client struct {
	vc *govultr.Client
	// default timeouts per operation
	listTimeout   time.Duration
	getTimeout    time.Duration
	mutateTimeout time.Duration
}

// New returns a new Vultr cloud adapter using the provided API key.
func New(apiKey string) *Client {
	ctx := context.Background()
	ts := (&oauth2.Config{}).TokenSource(ctx, &oauth2.Token{AccessToken: apiKey})
	vc := govultr.NewClient(oauth2.NewClient(ctx, ts))
	return &Client{vc: vc, listTimeout: 30 * time.Second, getTimeout: 30 * time.Second, mutateTimeout: 60 * time.Second}
}

// WithClient allows constructing the adapter from an existing govultr.Client.
func WithClient(vc *govultr.Client) *Client {
	return &Client{vc: vc, listTimeout: 30 * time.Second, getTimeout: 30 * time.Second, mutateTimeout: 60 * time.Second}
}

func (c *Client) withTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

// ---------------- Instances ----------------

func (c *Client) ListInstances(ctx context.Context) ([]domain.Instance, error) {
	ctx, cancel := c.withTimeout(ctx, c.listTimeout)
	defer cancel()
	items, _, _, err := c.vc.Instance.List(ctx, &govultr.ListOptions{PerPage: 200})
	if err != nil {
		return nil, fmt.Errorf("list instances: %w", err)
	}
	out := make([]domain.Instance, 0, len(items))
	for _, in := range items {
		out = append(out, domain.Instance{
			ID:         in.ID,
			Label:      in.Label,
			Region:     in.Region,
			Plan:       in.Plan,
			Hostname:   in.Hostname,
			Status:     normalizeStatus(in.Status),
			SnapshotID: in.SnapshotID,
		})
	}
	return out, nil
}

func (c *Client) GetInstance(ctx context.Context, id string) (domain.Instance, error) {
	ctx, cancel := c.withTimeout(ctx, c.getTimeout)
	defer cancel()
	in, _, err := c.vc.Instance.Get(ctx, id)
	if err != nil {
		return domain.Instance{}, fmt.Errorf("get instance %s: %w", id, err)
	}
	return domain.Instance{
		ID:       in.ID,
		Label:    in.Label,
		Region:   in.Region,
		Plan:     in.Plan,
		Hostname: in.Hostname,
		Status:   normalizeStatus(in.Status),
	}, nil
}

func (c *Client) StartInstance(ctx context.Context, id string) error {
	ctx, cancel := c.withTimeout(ctx, c.mutateTimeout)
	defer cancel()
	if err := c.vc.Instance.Start(ctx, id); err != nil {
		return fmt.Errorf("start instance %s: %w", id, err)
	}
	return nil
}

func (c *Client) HaltInstance(ctx context.Context, id string) error {
	ctx, cancel := c.withTimeout(ctx, c.mutateTimeout)
	defer cancel()
	if err := c.vc.Instance.Halt(ctx, id); err != nil {
		return fmt.Errorf("halt instance %s: %w", id, err)
	}
	return nil
}

func (c *Client) DeleteInstance(ctx context.Context, id string) error {
	ctx, cancel := c.withTimeout(ctx, c.mutateTimeout)
	defer cancel()
	if err := c.vc.Instance.Delete(ctx, id); err != nil {
		return fmt.Errorf("delete instance %s: %w", id, err)
	}
	return nil
}

func (c *Client) CreateInstanceFromSnapshot(ctx context.Context, snap domain.Snapshot, plan, region, label, hostname string) (domain.Instance, error) {
	ctx, cancel := c.withTimeout(ctx, c.mutateTimeout)
	defer cancel()
	req := &govultr.InstanceCreateReq{
		Region:          region,
		Plan:            plan,
		SnapshotID:      snap.ID,
		Label:           label,
		Hostname:        hostname,
		EnableIPv6:      govultr.BoolToBoolPtr(true),
		ActivationEmail: govultr.BoolToBoolPtr(false),
	}
	in, _, err := c.vc.Instance.Create(ctx, req)
	if err != nil {
		return domain.Instance{}, fmt.Errorf("create instance from snapshot %s: %w", snap.ID, err)
	}
	return domain.Instance{ID: in.ID, Label: in.Label, Region: in.Region, Plan: in.Plan, Hostname: in.Hostname, Status: normalizeStatus(in.Status)}, nil
}

// ---------------- Snapshots ----------------

func (c *Client) ListSnapshots(ctx context.Context) ([]domain.Snapshot, error) {
	ctx, cancel := c.withTimeout(ctx, c.listTimeout)
	defer cancel()
	snaps, _, _, err := c.vc.Snapshot.List(ctx, &govultr.ListOptions{PerPage: 500})
	if err != nil {
		return nil, fmt.Errorf("list snapshots: %w", err)
	}
	out := make([]domain.Snapshot, 0, len(snaps))
	for _, sn := range snaps {
		out = append(out, domain.Snapshot{ID: sn.ID, Description: sn.Description, DateCreated: sn.DateCreated})
	}
	return out, nil
}

func (c *Client) CreateSnapshot(ctx context.Context, instanceID, description string) (domain.Snapshot, error) {
	ctx, cancel := c.withTimeout(ctx, c.mutateTimeout)
	defer cancel()
	sn, _, err := c.vc.Snapshot.Create(ctx, &govultr.SnapshotReq{InstanceID: instanceID, Description: description})
	if err != nil {
		return domain.Snapshot{}, fmt.Errorf("create snapshot: %w", err)
	}
	return domain.Snapshot{ID: sn.ID, Description: sn.Description, DateCreated: sn.DateCreated}, nil
}

func (c *Client) DeleteSnapshot(ctx context.Context, id string) error {
	ctx, cancel := c.withTimeout(ctx, c.mutateTimeout)
	defer cancel()
	if err := c.vc.Snapshot.Delete(ctx, id); err != nil {
		return fmt.Errorf("delete snapshot %s: %w", id, err)
	}
	return nil
}

// normalizeStatus maps Vultr statuses to a concise set used by UI badges.
func normalizeStatus(s string) string {
	low := strings.ToLower(s)
	switch low {
	case "ok", "active", "running":
		return "active"
	case "halted", "stopped", "off":
		return "stopped"
	}
	if strings.Contains(low, "snapshot") {
		return "snapshot"
	}
	if strings.Contains(low, "lock") {
		return "locked"
	}
	if strings.Contains(low, "pending") {
		return "pending"
	}
	if strings.Contains(low, "install") {
		return "installing"
	}
	if strings.Contains(low, "rebuild") {
		return "rebuilding"
	}
	return low
}
