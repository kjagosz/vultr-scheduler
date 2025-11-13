package app

import (
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kjagosz/vultr-scheduler/internal/domain"

	"github.com/vultr/govultr/v3"
)

// App holds runtime state and core business logic (scheduler actions, persistence helpers).
// It intentionally depends on the Vultr SDK client for now (Option A: move without behavior changes).
// API handlers are in internal/api and interact with App through ForceNow and scheduler tick.
type App struct {
	client    *govultr.Client
	ntfyURL   string
	store     domain.Store
	templates *template.Template // currently unused here but kept to preserve structure
	mu        sync.Mutex

	// auth (not used here; auth is handled in internal/auth)
	basicUser string
	basicPass string
	uiToken   string

	// metrics facade
	metrics domain.Metrics
}

// NewApp constructs the application runtime.
func NewApp(client *govultr.Client, ntfyURL string, store domain.Store, tmpl *template.Template, basicUser, basicPass, uiToken string, metrics domain.Metrics) *App {
	return &App{
		client:    client,
		ntfyURL:   ntfyURL,
		store:     store,
		templates: tmpl,
		basicUser: basicUser,
		basicPass: basicPass,
		uiToken:   uiToken,
		metrics:   metrics,
	}
}

// Logger implementation (domain.Logger)
func (a *App) Infof(format string, v ...interface{})  { log.Printf("[INFO] "+format, v...) }
func (a *App) Warnf(format string, v ...interface{})  { log.Printf("[WARN] "+format, v...) }
func (a *App) Errorf(format string, v ...interface{}) { log.Printf("[ERROR] "+format, v...) }

// --------------------------- Scheduler ---------------------------

// SchedulerTick performs a single pass over all schedules. It is invoked by the scheduler package every minute.
func (a *App) SchedulerTick(ctx context.Context) {
	scheds, err := a.listSchedules()
	if err != nil {
		a.Errorf("listSchedules: %v", err)
		return
	}
	for _, s := range scheds {
		a.Infof("schedule tick for %s (%s)", s.Label, s.InstanceID)
		if !s.Enabled {
			continue
		}
		active := isActiveNow(s)
		child, cancel := context.WithTimeout(ctx, 60*time.Minute)
		if active {
			a.Infof("inside active window → ensure running: %s", s.InstanceID)
			if _, err := a.ensureRunning(child, s); err != nil {
				a.metrics.IncError("ensure_running")
				a.Errorf("ensureRunning %s: %v", s.InstanceID, err)
			} else {
				a.metrics.IncAction("wake")
			}
		} else {
			// If a snapshot is in progress (or instance locked), skip sleep actions for this tick
			if busy, st := a.isScheduleBusy(child, s); busy {
				a.Infof("instance %s busy=%s → skipping sleep action this tick", s.InstanceID, st)
				a.setRuntime(&s, "snapshot in progress")
				cancel()
				continue
			}
			a.Warnf("outside active window → action=%s: %s", s.Action, s.InstanceID)

			switch s.Action {
			case domain.SleepStop:
				if err := a.stopInstance(child, s); err != nil {
					a.metrics.IncError("stop")
					a.Errorf("stop %s: %v", s.InstanceID, err)
				} else {
					a.metrics.IncAction("stop")
				}
			case domain.SleepStopSnapshot:
				if err := a.snapshotAndMaybePrune(child, s); err != nil {
					if errors.Is(err, domain.ErrSnapshotBusy) {
						a.Infof("snapshot skipped (busy) for %s", s.InstanceID)
					} else {
						a.metrics.IncError("snapshot")
						a.Errorf("snapshot %s: %v", s.InstanceID, err)
					}
				}
				if err := a.stopInstance(child, s); err != nil {
					a.metrics.IncError("stop")
					a.Errorf("stop %s: %v", s.InstanceID, err)
				} else {
					a.metrics.IncAction("stop_snapshot")
				}
			default:
				if err := a.snapshotDestroyAndPrune(child, s); err != nil {
					a.metrics.IncError("destroy")
					a.Errorf("sleep %s: %v", s.InstanceID, err)
				} else {
					a.metrics.IncAction("destroy")
				}
			}
		}
		cancel()
	}
}

// ForceNow triggers an immediate wake or sleep action for the given schedule.
func (a *App) ForceNow(ctx context.Context, instanceID, action string) error {
	s, err := a.getSchedule(instanceID)
	if err != nil {
		return err
	}
	switch action {
	case "sleep":
		switch s.Action {
		case domain.SleepStop:
			a.Infof("forcing STOP on %s", s.InstanceID)
			if err := a.stopInstance(ctx, s); err != nil {
				return err
			}
		case domain.SleepStopSnapshot:
			a.Infof("forcing SNAPSHOT+PRUNE then STOP on %s", s.InstanceID)
			a.setRuntime(&s, "snapshot in progress")
			if err := a.snapshotAndMaybePrune(ctx, s); err != nil {
				return err
			}
			if err := a.stopInstance(ctx, s); err != nil {
				return err
			}
		default:
			a.Warnf("forcing SNAPSHOT+DESTROY on %s", s.InstanceID)
			if err := a.snapshotDestroyAndPrune(ctx, s); err != nil {
				return err
			}
		}
	case "wake":
		a.Infof("forcing WAKE on %s", s.InstanceID)
		if _, err := a.ensureRunning(ctx, s); err != nil {
			return err
		}
	default:
		return fmt.Errorf("invalid action: %s", action)
	}
	return nil
}

// --------------------------- Core actions ---------------------------

// inspect snapshots list and detect a snapshot in progress for this schedule (by SnapPrefix)
func (a *App) hasPendingSnapshot(ctx context.Context, s domain.Schedule) (bool, string) {
	list, _, _, err := a.client.Snapshot.List(ctx, &govultr.ListOptions{PerPage: 500})
	if err != nil {
		return false, ""
	}
	for _, sn := range list {
		if !strings.HasPrefix(sn.Description, s.SnapPrefix) {
			continue
		}
		st := strings.ToLower(strings.TrimSpace(sn.Status))
		// anything not complete/available => in progress
		if st != "complete" && st != "available" {
			return true, st
		}
	}
	return false, ""
}

// Combined busy detector using both snapshots list and instance state
func (a *App) isScheduleBusy(ctx context.Context, s domain.Schedule) (bool, string) {
	if ok, st := a.hasPendingSnapshot(ctx, s); ok {
		return true, "snapshot-" + st
	}
	return a.isInstanceBusy(ctx, s.InstanceID)
}

func (a *App) isInstanceBusy(ctx context.Context, id string) (bool, string) {
	inst, _, err := a.client.Instance.Get(ctx, id)
	if err != nil {
		return false, ""
	}
	st := strings.ToLower(strings.TrimSpace(inst.Status))
	if st == "snapshot" || st == "locked" || st == "rebuilding" || st == "pending" || st == "installing" {
		return true, st
	}
	if st != "active" && st != "stopped" && st != "ok" {
		return true, st
	}
	return false, st
}

// Try to relink schedule to an existing instance by matching Label or Hostname.
// Returns true if a matching instance was found (and schedule possibly updated).
func (a *App) reconcileByLabel(ctx context.Context, s *domain.Schedule) bool {
	instances, _, _, err := a.client.Instance.List(ctx, &govultr.ListOptions{PerPage: 200})
	if err != nil {
		a.Errorf("reconcile list instances: %v", err)
		return false
	}
	for _, in := range instances {
		if in.Label == s.Label || in.Hostname == s.Hostname {
			if in.ID != s.InstanceID {
				old := s.InstanceID
				s.InstanceID = in.ID
				if err := a.saveSchedule(*s); err != nil {
					a.Errorf("reconcile save schedule failed: old=%s new=%s err=%v", old, s.InstanceID, err)
				} else {
					a.Infof("relinked schedule by label: old=%s -> new=%s (label=%q hostname=%q)", old, s.InstanceID, s.Label, s.Hostname)
				}
			}
			return true
		}
	}
	return false
}

func (a *App) setRuntime(s *domain.Schedule, status string) {
	old := s.RuntimeStatus
	s.RuntimeStatus = status
	_ = a.saveSchedule(*s)
	a.Infof("runtime status change: %s from=%q to=%q", s.InstanceID, old, status)
}

func (a *App) setError(s *domain.Schedule, where string, err error) {
	s.LastError = err.Error()
	s.RuntimeStatus = "error"
	_ = a.saveSchedule(*s)
	a.Errorf("action failed: %s where=%s err=%v", s.InstanceID, where, err)
}

func (a *App) ensureRunning(ctx context.Context, s domain.Schedule) (string, error) {
	a.setRuntime(&s, "ensure-running")
	a.Infof("ensureRunning: checking instance %s", s.InstanceID)
	inst, _, err := a.client.Instance.Get(ctx, s.InstanceID)
	if err == nil {
		if strings.EqualFold(inst.Status, "active") {
			a.setRuntime(&s, "running")
			return inst.ID, nil
		}
		if busy, st := a.isScheduleBusy(ctx, s); busy {
			a.Infof("ensureRunning: instance %s busy=%s → waiting", s.InstanceID, st)
			a.setRuntime(&s, "snapshot in progress")
			return s.InstanceID, nil
		}
		a.Infof("ensureRunning: starting %s", s.InstanceID)
		a.setRuntime(&s, "starting")

		if err := a.client.Instance.Start(ctx, s.InstanceID); err != nil {
			a.setError(&s, "start", err)
			return "", fmt.Errorf("start: %w", err)
		}
		a.notify("info", fmt.Sprintf("Started instance %s (%s)", s.Label, s.InstanceID))
		a.setRuntime(&s, "running")
		return s.InstanceID, nil
	}

	// Try to relink by label/hostname, then retry
	if a.reconcileByLabel(ctx, &s) {
		if inst2, _, err2 := a.client.Instance.Get(ctx, s.InstanceID); err2 == nil {
			if strings.EqualFold(inst2.Status, "active") {
				a.setRuntime(&s, "running")
				return inst2.ID, nil
			}
			a.setRuntime(&s, "starting")
			if err := a.client.Instance.Start(ctx, s.InstanceID); err != nil {
				a.setError(&s, "start", err)
				return "", fmt.Errorf("start: %w", err)
			}
			a.notify("info", fmt.Sprintf("Started instance %s (%s)", s.Label, s.InstanceID))
			a.setRuntime(&s, "running")
			return s.InstanceID, nil
		}
	}
	// Not found after reconcile -> restore from latest snapshot
	return a.restoreLatestAndStart(ctx, s)
}

func (a *App) stopInstance(ctx context.Context, s domain.Schedule) error {
	if busy, st := a.isScheduleBusy(ctx, s); busy {
		a.Infof("stop skipped: instance %s is busy=%s", s.InstanceID, st)
		a.setRuntime(&s, "snapshot in progress")
		return nil
	}
	a.Infof("halting instance %s", s.InstanceID)
	a.setRuntime(&s, "stopping")
	if err := a.client.Instance.Halt(ctx, s.InstanceID); err != nil {
		a.setError(&s, "halt", err)
		return fmt.Errorf("halt: %w", err)
	}
	a.notify("warn", fmt.Sprintf("Stopped instance %s (%s)", s.Label, s.InstanceID))
	a.setRuntime(&s, "stopped")
	return nil
}

func (a *App) restoreLatestAndStart(ctx context.Context, s domain.Schedule) (string, error) {
	snap, err := a.latestSnapshot(ctx, s)
	if err != nil {
		return "", err
	}
	if snap == nil {
		return "", errors.New("no snapshot available to restore")
	}
	a.setRuntime(&s, "restoring")
	a.Infof("restoring instance from snapshot id=%s desc=%q for %s", snap.ID, snap.Description, s.InstanceID)

	req := &govultr.InstanceCreateReq{
		Label:      s.Label,
		Hostname:   s.Hostname,
		Region:     s.Region,
		Plan:       s.Plan,
		SnapshotID: snap.ID, // IMPORTANT
	}
	inst, _, err := a.client.Instance.Create(ctx, req)
	if err != nil {
		a.setError(&s, "create_from_snapshot", err)
		return "", fmt.Errorf("create from snapshot: %w", err)
	}
	a.notify("info", fmt.Sprintf("Restored instance %s from snapshot %s", inst.ID, snap.Description))
	a.setRuntime(&s, "running")
	return inst.ID, nil
}

// snapshot → prune → destroy
func (a *App) snapshotDestroyAndPrune(ctx context.Context, s domain.Schedule) error {
	a.setRuntime(&s, "sleep in progress")
	if _, _, err := a.client.Instance.Get(ctx, s.InstanceID); err != nil {
		a.setRuntime(&s, "prune-snapshots")
		return a.pruneSnapshots(ctx, s)
	}
	a.Warnf("snapshot+destroy for %s", s.InstanceID)
	if err := a.snapshotAndMaybePrune(ctx, s); err != nil {
		if errors.Is(err, domain.ErrSnapshotBusy) {
			return nil
		}
		return err
	}
	if err := a.client.Instance.Delete(ctx, s.InstanceID); err != nil {
		a.setError(&s, "destroy", err)
		return fmt.Errorf("destroy: %w", err)
	}
	a.setRuntime(&s, "slept (destroyed)")
	a.notify("warn", fmt.Sprintf("Destroyed instance %s (%s)", s.Label, s.InstanceID))
	return nil
}

// creates snapshot (measure) → prune older (keep latest)
func (a *App) snapshotAndMaybePrune(ctx context.Context, s domain.Schedule) error {
	label := fmt.Sprintf("%s-%s", s.SnapPrefix, time.Now().UTC().Format("20060102-150405"))
	a.Infof("creating snapshot for %s with label %s", s.InstanceID, label)
	a.setRuntime(&s, "snapshot in progress")
	snapReq := &govultr.SnapshotReq{InstanceID: s.InstanceID, Description: label}
	start := time.Now()
	if busy, st := a.isScheduleBusy(ctx, s); busy {
		a.Infof("snapshot skipped: instance %s is busy=%s", s.InstanceID, st)
		a.setRuntime(&s, "snapshot in progress")
		return domain.ErrSnapshotBusy
	}
	snap, _, err := a.client.Snapshot.Create(ctx, snapReq)
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "locked") || strings.Contains(msg, "snapshot") || strings.Contains(msg, "busy") {
			a.Infof("snapshot already in progress/locked for %s: %v", s.InstanceID, err)
			a.setRuntime(&s, "snapshot in progress")
			return domain.ErrSnapshotBusy
		}
		a.setError(&s, "snapshot_create", err)
		return fmt.Errorf("snapshot create: %w", err)
	}
	if err := a.waitSnapshotComplete(ctx, snap.ID); err != nil {
		a.setError(&s, "snapshot_wait", err)
		return fmt.Errorf("wait snapshot: %w", err)
	}
	dur := time.Since(start)
	a.metrics.ObserveSnapshotDuration(dur.Seconds())
	s.LastSnapshotSec = int64(dur / time.Second)
	s.LastSnapshotAt = time.Now().UTC().Format(time.RFC3339)
	_ = a.saveSchedule(s)
	a.Infof("snapshot completed for %s in %v", s.InstanceID, dur)
	a.setRuntime(&s, "snapshot complete")

	if err := a.pruneSnapshots(ctx, s); err != nil {
		a.setError(&s, "prune", err)
		return fmt.Errorf("prune: %w", err)
	}
	return nil
}

func (a *App) latestSnapshot(ctx context.Context, s domain.Schedule) (*govultr.Snapshot, error) {
	list, _, _, err := a.client.Snapshot.List(ctx, &govultr.ListOptions{PerPage: 500})
	if err != nil {
		return nil, err
	}
	var snaps []govultr.Snapshot
	for _, sn := range list {
		if strings.HasPrefix(sn.Description, s.SnapPrefix) {
			snaps = append(snaps, sn)
		}
	}
	if len(snaps) == 0 {
		return nil, nil
	}
	sort.Slice(snaps, func(i, j int) bool {
		return parseVultrTime(snaps[i].DateCreated).After(parseVultrTime(snaps[j].DateCreated))
	})
	return &snaps[0], nil
}

func (a *App) pruneSnapshots(ctx context.Context, s domain.Schedule) error {
	list, _, _, err := a.client.Snapshot.List(ctx, &govultr.ListOptions{PerPage: 500})
	if err != nil {
		return err
	}
	var snaps []govultr.Snapshot
	for _, sn := range list {
		if strings.HasPrefix(sn.Description, s.SnapPrefix) {
			snaps = append(snaps, sn)
		}
	}
	sort.Slice(snaps, func(i, j int) bool {
		return parseVultrTime(snaps[i].DateCreated).After(parseVultrTime(snaps[j].DateCreated))
	})
	for i := 1; i < len(snaps); i++ {
		a.Infof("deleting old snapshot %s (%s)", snaps[i].ID, snaps[i].Description)
		a.setRuntime(&s, "pruning old snapshot "+snaps[i].ID)
		if err := a.client.Snapshot.Delete(ctx, snaps[i].ID); err != nil {
			log.Printf("delete snapshot %s: %v", snaps[i].ID, err)
			a.metrics.IncError("delete_snapshot")
		} else {
			a.notify("info", fmt.Sprintf("Deleted old snapshot %s", snaps[i].Description))
			a.metrics.IncAction("delete_snapshot")
		}
	}
	return nil
}

func (a *App) waitSnapshotComplete(ctx context.Context, id string) error {
	a.Infof("waiting for snapshot %s to complete", id)
	deadline := time.Now().Add(60 * time.Minute)
	for {
		if time.Now().After(deadline) {
			return errors.New("snapshot timeout")
		}
		sn, _, err := a.client.Snapshot.Get(ctx, id)
		if err != nil {
			return err
		}
		st := strings.ToLower(sn.Status)
		if st == "complete" || st == "available" {
			a.Infof("snapshot %s is complete", id)
			return nil
		}
		time.Sleep(15 * time.Second)
	}
}

// --------------------------- Store ---------------------------

func toDomainSchedule(s domain.Schedule) domain.Schedule   { return s }
func fromDomainSchedule(s domain.Schedule) domain.Schedule { return s }

func (a *App) saveSchedule(s domain.Schedule) error {
	ctx := context.Background()
	return a.store.Save(ctx, toDomainSchedule(s))
}

func (a *App) getSchedule(id string) (domain.Schedule, error) {
	ctx := context.Background()
	ds, err := a.store.Get(ctx, id)
	if err != nil {
		return domain.Schedule{}, err
	}
	return fromDomainSchedule(ds), nil
}

func (a *App) listSchedules() ([]domain.Schedule, error) {
	byPrefix := make(map[string]domain.Schedule)

	// Fetch live instances to prefer existing ones
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	instances, _, _, errList := a.client.Instance.List(ctx, &govultr.ListOptions{PerPage: 200})
	if errList != nil {
		// Do not fail listing if cloud failed
		a.Errorf("listSchedules: list instances failed: %v", errList)
	}
	live := make(map[string]bool, len(instances))
	for _, in := range instances {
		live[in.ID] = true
	}

	// One-time list of snapshots to backfill LastSnapshotAt after import
	snaps, _, _, errSnap := a.client.Snapshot.List(ctx, &govultr.ListOptions{PerPage: 500})
	if errSnap != nil {
		a.Errorf("listSchedules: list snapshots failed: %v", errSnap)
	}

	slist, err := a.store.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	for _, ds := range slist {
		s := fromDomainSchedule(ds)
		if s.SnapPrefix == "" && s.InstanceID != "" {
			s.SnapPrefix = makeSnapPrefix(s.InstanceID)
		}
		// Backfill LastSnapshotAt after import if empty
		if s.LastSnapshotAt == "" && s.SnapPrefix != "" && len(snaps) > 0 {
			var latest time.Time
			var ts string
			for _, sn := range snaps {
				if !strings.HasPrefix(sn.Description, s.SnapPrefix) {
					continue
				}
				t := parseVultrTime(sn.DateCreated)
				if t.After(latest) {
					latest = t
					ts = sn.DateCreated
				}
			}
			if !latest.IsZero() {
				s.LastSnapshotAt = ts
			}
		}
		key := s.SnapPrefix
		if key == "" {
			key = s.InstanceID
		}
		if key == "" {
			key = s.Label + "|" + s.Region + "|" + s.Plan
		}
		if existing, ok := byPrefix[key]; ok {
			existsNew := live[s.InstanceID]
			existsOld := live[existing.InstanceID]
			switch {
			case existsNew && !existsOld:
				byPrefix[key] = s
			case !existsNew && existsOld:
				// keep existing
			default:
				newT := parseVultrTime(s.LastSnapshotAt)
				oldT := parseVultrTime(existing.LastSnapshotAt)
				if newT.After(oldT) {
					byPrefix[key] = s
				}
			}
		} else {
			byPrefix[key] = s
		}
	}

	res := make([]domain.Schedule, 0, len(byPrefix))
	for _, s := range byPrefix {
		res = append(res, s)
	}
	// Stable sort by label then instanceID
	sort.Slice(res, func(i, j int) bool {
		if res[i].Label == res[j].Label {
			return res[i].InstanceID < res[j].InstanceID
		}
		return res[i].Label < res[j].Label
	})
	return res, nil
}

// --------------------------- Utils & Notify ---------------------------

func parseHM(s string) (int, int) {
	parts := strings.SplitN(s, ":", 2)
	if len(parts) != 2 {
		return 0, 0
	}
	h, _ := strconv.Atoi(parts[0])
	m, _ := strconv.Atoi(parts[1])
	if h < 0 {
		h = 0
	}
	if h > 23 {
		h = h % 24
	}
	if m < 0 {
		m = 0
	}
	if m > 59 {
		m = m % 60
	}
	return h, m
}

func pick(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func makeSnapPrefix(instanceID string) string {
	h := sha1.Sum([]byte(instanceID))
	return fmt.Sprintf("sched-%x", h[:6])
}

func parseVultrTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	layouts := []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05Z07:00"}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func isActiveNow(s domain.Schedule) bool {
	tz, err := time.LoadLocation(s.TimeZone)
	if err != nil {
		tz = time.Local
	}
	now := time.Now().In(tz)
	wd := int(now.Weekday())
	nowMin := now.Hour()*60 + now.Minute()
	for _, w := range s.Windows {
		if !dayMatches(w.Days, wd) {
			continue
		}
		sh, sm := parseHM(w.Start)
		eh, em := parseHM(w.End)
		start := sh*60 + sm
		end := eh*60 + em
		if start == end {
			continue
		}
		if start < end {
			if nowMin >= start && nowMin < end {
				return true
			}
		} else {
			if nowMin >= start || nowMin < end {
				return true
			}
		}
	}
	return false
}

func dayMatches(expr string, wd int) bool {
	expr = strings.TrimSpace(expr)
	if expr == "*" || expr == "" {
		return true
	}
	parts := strings.Split(expr, ",")
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == strconv.Itoa(wd) {
			return true
		}
		if strings.Contains(p, "-") {
			ab := strings.SplitN(p, "-", 2)
			if len(ab) == 2 {
				a, _ := strconv.Atoi(strings.TrimSpace(ab[0]))
				b, _ := strconv.Atoi(strings.TrimSpace(ab[1]))
				if a <= b {
					if wd >= a && wd <= b {
						return true
					}
				} else {
					if wd >= a || wd <= b {
						return true
					}
				}
			}
		}
	}
	return false
}

func (a *App) notify(level, msg string) {
	if strings.TrimSpace(a.ntfyURL) == "" {
		log.Printf("[%s] %s", level, msg)
		return
	}
	go func() {
		req, _ := http.NewRequest(http.MethodPost, a.ntfyURL, strings.NewReader(msg))
		req.Header.Set("Title", fmt.Sprintf("Vultr Scheduler: %s", strings.Title(level)))
		switch strings.ToLower(level) {
		case "error":
			req.Header.Set("Priority", "5")
		case "warn":
			req.Header.Set("Priority", "4")
		default:
			req.Header.Set("Priority", "3")
		}
		resp, err := http.DefaultClient.Do(req)
		if err == nil && resp != nil {
			_ = resp.Body.Close()
		}
	}()
}
