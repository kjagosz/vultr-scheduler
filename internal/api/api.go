package api

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kjagosz/vultr-scheduler/internal/auth"
	"github.com/kjagosz/vultr-scheduler/internal/domain"
)

// ForceNowFunc abstracts the force action callback implemented by the app/scheduler.
// action is "wake" or "sleep".
type ForceNowFunc func(ctx context.Context, instanceID, action string) error

// Metrics is a tiny subset needed here (compatible with domain.Metrics).
type Metrics interface {
	IncError(where string)
}

// API wires HTTP handlers using domain interfaces and the cloud adapter.
type API struct {
	Cloud     domain.Cloud
	Store     domain.Store
	Templates *template.Template
	Logger    domain.Logger
	Metrics   Metrics
	ForceNow  ForceNowFunc

	Guard func(http.Handler) http.Handler
}

func New(cloud domain.Cloud, store domain.Store, tmpl *template.Template, logger domain.Logger, metrics Metrics, force ForceNowFunc, basicUser, basicPass, uiToken string) *API {
	return &API{
		Cloud:     cloud,
		Store:     store,
		Templates: tmpl,
		Logger:    logger,
		Metrics:   metrics,
		ForceNow:  force,
		Guard:     auth.Guard(basicUser, basicPass, uiToken),
	}
}

// Routes returns an http.Handler with all API routes registered and wrapped in auth guard.
func (a *API) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", a.handleIndex)
	mux.HandleFunc("/save", a.handleSave)
	mux.HandleFunc("/toggle", a.handleToggle)
	mux.HandleFunc("/delete", a.handleDelete)
	mux.HandleFunc("/actions/force-now", a.handleForce)
	mux.HandleFunc("/config/export", a.handleExport)
	mux.HandleFunc("/config/import", a.handleImport)
	mux.HandleFunc("/api/status", a.handleStatus)
	return a.Guard(mux)
}

// --------------------------- Handlers ---------------------------

func (a *API) handleIndex(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a.Logger.Infof("GET / from %s", r.RemoteAddr)

	instances, err := a.Cloud.ListInstances(ctx)
	if err != nil {
		if a.Metrics != nil {
			a.Metrics.IncError("list_instances")
		}
		a.Logger.Errorf("list instances: %v", err)
	}

	scheds, _ := a.listSchedules(ctx)

	// attach live status
	st := make(map[string]string, len(instances))
	for _, in := range instances {
		st[in.ID] = in.Status
	}
	for i := range scheds {
		if v, ok := st[scheds[i].InstanceID]; ok {
			scheds[i].InstanceStatus = v
			continue
		}
		// try to relink by label/hostname when the instance id is absent
		if a.reconcileByLabel(ctx, &scheds[i]) {
			// refresh status after relink
			if v2, ok2 := st[scheds[i].InstanceID]; ok2 {
				scheds[i].InstanceStatus = v2
				continue
			}
		}
		scheds[i].InstanceStatus = "absent"
	}

	if err := a.Templates.ExecuteTemplate(w, "index.html", struct {
		Instances []domain.Instance
		Schedules []domain.Schedule
	}{instances, scheds}); err != nil {
		a.Logger.Errorf("template render: %v", err)
	}
}

func (a *API) handleSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	a.Logger.Infof("POST /save from %s", r.RemoteAddr)

	id := strings.TrimSpace(r.Form.Get("instance_id"))
	if id == "" {
		http.Error(w, "instance_id required", 400)
		return
	}
	tz := strings.TrimSpace(r.Form.Get("time_zone"))
	if tz == "" {
		tz = "Europe/Warsaw"
	}
	windowsJSON := r.Form.Get("windows_json")
	var wins []domain.Window
	if windowsJSON != "" {
		if err := json.Unmarshal([]byte(windowsJSON), &wins); err != nil {
			http.Error(w, "invalid windows JSON", 400)
			return
		}
	}
	if err := domain.ValidateWindows(wins); err != nil {
		http.Error(w, fmt.Sprintf("windows invalid: %v", err), 400)
		return
	}
	if len(wins) == 0 {
		wins = []domain.Window{{Days: "1-5", Start: "08:00", End: "20:00"}}
	}

	act := domain.SleepAction(r.Form.Get("sleep_action"))
	if act != domain.SleepDestroy && act != domain.SleepStop && act != domain.SleepStopSnapshot {
		act = domain.SleepDestroy
	}

	ctx := r.Context()
	inst, err := a.Cloud.GetInstance(ctx, id)
	if err != nil {
		http.Error(w, fmt.Sprintf("get instance: %v", err), 500)
		return
	}

	s := domain.Schedule{
		InstanceID: id,
		Label:      domain.Pick(inst.Label, inst.Hostname),
		Region:     inst.Region,
		Plan:       inst.Plan,
		Hostname:   inst.Hostname,
		TimeZone:   tz,
		Enabled:    true,
		SnapPrefix: domain.MakeSnapPrefix(id),
		Windows:    wins,
		Action:     act,
	}
	if err := a.Store.Save(ctx, s); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	a.Logger.Infof("saved schedule: instance=%s label=%s action=%s windows=%d", s.InstanceID, s.Label, s.Action, len(s.Windows))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *API) handleToggle(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	id := r.Form.Get("instance_id")
	en := r.Form.Get("enabled") != ""
	ctx := r.Context()
	s, err := a.Store.Get(ctx, id)
	if err != nil {
		http.Error(w, "not found", 404)
		return
	}
	s.Enabled = en
	if err := a.Store.Save(ctx, s); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	a.Logger.Infof("toggled schedule: instance=%s enabled=%v", id, en)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *API) handleDelete(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	id := r.Form.Get("instance_id")
	ctx := r.Context()
	if err := a.Store.Delete(ctx, id); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	a.Logger.Warnf("deleted schedule: instance=%s", id)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *API) handleForce(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	id := r.Form.Get("instance_id")
	action := r.Form.Get("action")
	a.Logger.Infof("POST /actions/force-now action=%s instance=%s from %s", action, id, r.RemoteAddr)
	if a.ForceNow == nil {
		http.Error(w, "force not available", 501)
		return
	}
	if err := a.ForceNow(r.Context(), id, action); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// Export schedules as JSON
func (a *API) handleExport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	scheds, err := a.listSchedules(ctx)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(scheds)
}

// Import schedules from JSON array
func (a *API) handleImport(w http.ResponseWriter, r *http.Request) {
	var body []byte
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		body = b
	}
	var scheds []domain.Schedule
	if err := json.Unmarshal(body, &scheds); err != nil {
		http.Error(w, "invalid json", 400)
		return
	}
	ctx := r.Context()
	for _, s := range scheds {
		if s.InstanceID == "" {
			continue
		}
		if s.TimeZone == "" {
			s.TimeZone = "Europe/Warsaw"
		}
		if err := domain.ValidateWindows(s.Windows); err != nil {
			http.Error(w, "windows invalid: "+err.Error(), 400)
			return
		}
		if s.SnapPrefix == "" {
			s.SnapPrefix = domain.MakeSnapPrefix(s.InstanceID)
		}
		if err := a.Store.Save(ctx, s); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// List instances once
	instances, _ := a.Cloud.ListInstances(ctx)
	instStatus := make(map[string]string, len(instances))
	for _, in := range instances {
		instStatus[in.ID] = in.Status
	}

	scheds, err := a.Store.ListAll(ctx)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	out := make([]domain.StatusView, 0, len(scheds))
	for _, s := range scheds {
		st := instStatus[s.InstanceID]
		out = append(out, domain.StatusView{
			InstanceID:        s.InstanceID,
			InstanceStatus:    st,
			RuntimeStatus:     s.RuntimeStatus,
			LastSnapshotSec:   s.LastSnapshotSec,
			LastSnapshotAt:    s.LastSnapshotAt,
			NextTransitionSec: nextTransitionSeconds(s),
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// --------------------------- Helpers (copy/adjust from main) ---------------------------

func (a *API) listSchedules(ctx context.Context) ([]domain.Schedule, error) {
	byPrefix := make(map[string]domain.Schedule)

	instances, errList := a.Cloud.ListInstances(ctx)
	if errList != nil {
		a.Logger.Errorf("listSchedules: list instances failed: %v", errList)
	}
	live := make(map[string]bool, len(instances))
	for _, in := range instances {
		live[in.ID] = true
	}

	snaps, errSnap := a.Cloud.ListSnapshots(ctx)
	if errSnap != nil {
		a.Logger.Errorf("listSchedules: list snapshots failed: %v", errSnap)
	}

	slist, err := a.Store.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range slist {
		if s.SnapPrefix == "" && s.InstanceID != "" {
			s.SnapPrefix = domain.MakeSnapPrefix(s.InstanceID)
		}
		if s.LastSnapshotAt == "" && s.SnapPrefix != "" && len(snaps) > 0 {
			var latest time.Time
			var ts string
			for _, sn := range snaps {
				if !strings.HasPrefix(sn.Description, s.SnapPrefix) {
					continue
				}
				t := domain.ParseVultrTime(sn.DateCreated)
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
				newT := domain.ParseVultrTime(s.LastSnapshotAt)
				oldT := domain.ParseVultrTime(existing.LastSnapshotAt)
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
	sort.Slice(res, func(i, j int) bool {
		if res[i].Label == res[j].Label {
			return res[i].InstanceID < res[j].InstanceID
		}
		return res[i].Label < res[j].Label
	})
	return res, nil
}

// reconcileByLabel tries to re-link a schedule to a newly created instance when ID changed.
func (a *API) reconcileByLabel(ctx context.Context, s *domain.Schedule) bool {
	if s.InstanceID != "" {
		return false
	}
	// Find instances matching label/hostname/plan/region
	instances, err := a.Cloud.ListInstances(ctx)
	if err != nil {
		return false
	}
	for _, in := range instances {
		if strings.EqualFold(in.Label, s.Label) || strings.EqualFold(in.Hostname, s.Hostname) {
			if in.Plan == s.Plan && in.Region == s.Region {
				s.InstanceID = in.ID
				_ = a.Store.Save(ctx, *s)
				return true
			}
		}
	}
	return false
}

// nextTransitionSeconds computes seconds until next window transition relative to now in schedule's TZ.
func nextTransitionSeconds(s domain.Schedule) int64 {
	loc, err := time.LoadLocation(domain.Pick(s.TimeZone, "Europe/Warsaw"))
	if err != nil {
		loc = time.Local
	}
	now := time.Now().In(loc)
	wd := int(now.Weekday()) // 0..6 Sun..Sat

	// Build a map day->intervals (minutes since midnight) like domain.ValidateWindows logic
	perDay := make(map[int][][2]int)
	for _, w := range s.Windows {
		sh, sm := domain.ParseHM(w.Start)
		eh, em := domain.ParseHM(w.End)
		start := sh*60 + sm
		end := eh*60 + em
		days := expandDaysLoose(w.Days)
		for d := range days {
			if start < end {
				perDay[d] = append(perDay[d], [2]int{start, end})
			} else {
				perDay[d] = append(perDay[d], [2]int{start, 24 * 60})
				nd := (d + 1) % 7
				perDay[nd] = append(perDay[nd], [2]int{0, end})
			}
		}
	}
	for d := range perDay {
		sort.Slice(perDay[d], func(i, j int) bool { return perDay[d][i][0] < perDay[d][j][0] })
	}

	minNow := now.Hour()*60 + now.Minute()
	// Determine if currently inside any interval today
	inside := false
	var curEnd int
	for _, iv := range perDay[wd] {
		if minNow >= iv[0] && minNow < iv[1] {
			inside = true
			curEnd = iv[1]
			break
		}
	}
	if inside {
		// next transition is end of current interval today
		return int64(curEnd-minNow) * 60
	}
	// otherwise next transition is start of the next interval in future days
	for i := 0; i < 7; i++ {
		d := (wd + i) % 7
		for _, iv := range perDay[d] {
			var deltaDays int
			if d == wd {
				if iv[0] > minNow {
					deltaDays = 0
				} else {
					continue
				}
			} else {
				deltaDays = (d - wd + 7) % 7
			}
			mins := iv[0] - minNow + deltaDays*24*60
			return int64(mins) * 60
		}
	}
	return 0
}

// expandDaysLoose parses day expressions allowing *, csv and ranges, ignoring invalid tokens.
func expandDaysLoose(expr string) map[int]bool {
	res := map[int]bool{}
	e := strings.TrimSpace(expr)
	if e == "" || e == "*" {
		for d := 0; d <= 6; d++ {
			res[d] = true
		}
		return res
	}
	parts := strings.Split(e, ",")
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.Contains(p, "-") {
			ab := strings.SplitN(p, "-", 2)
			if len(ab) != 2 {
				continue
			}
			a, errA := strconv.Atoi(strings.TrimSpace(ab[0]))
			b, errB := strconv.Atoi(strings.TrimSpace(ab[1]))
			if errA != nil || errB != nil || a < 0 || a > 6 || b < 0 || b > 6 {
				continue
			}
			if a <= b {
				for d := a; d <= b; d++ {
					res[d] = true
				}
			} else {
				for d := a; d <= 6; d++ {
					res[d] = true
				}
				for d := 0; d <= b; d++ {
					res[d] = true
				}
			}
		} else {
			d, err := strconv.Atoi(p)
			if err != nil || d < 0 || d > 6 {
				continue
			}
			res[d] = true
		}
	}
	if len(res) == 0 {
		for d := 0; d <= 6; d++ {
			res[d] = true
		}
	}
	return res
}
