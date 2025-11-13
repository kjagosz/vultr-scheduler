package domain

import (
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Core constants and errors
const (
	SchedulesBucket = "schedules"
)

var ErrSnapshotBusy = errors.New("snapshot busy")

// SleepAction defines behavior outside active windows.
type SleepAction string

const (
	SleepDestroy      SleepAction = "destroy"
	SleepStop         SleepAction = "stop"
	SleepStopSnapshot SleepAction = "stop+snapshot"
)

type Window struct {
	Days  string `json:"days"`  // 0-6 (Sun=0), ranges 1-5, CSV 1,2,6, or "*"
	Start string `json:"start"` // HH:MM
	End   string `json:"end"`   // HH:MM (exclusive)
}

type Schedule struct {
	InstanceID string      `json:"instance_id"`
	Label      string      `json:"label"`
	Region     string      `json:"region"`
	Plan       string      `json:"plan"`
	Hostname   string      `json:"hostname"`
	TimeZone   string      `json:"time_zone"`
	Enabled    bool        `json:"enabled"`
	SnapPrefix string      `json:"snap_prefix"`
	Windows    []Window    `json:"windows"`
	Action     SleepAction `json:"action"` // destroy | stop | stop+snapshot

	LastSnapshotSec int64  `json:"last_snapshot_sec"`
	LastSnapshotAt  string `json:"last_snapshot_at"`

	// live/persisted status
	RuntimeStatus  string `json:"runtime_status,omitempty"`  // our task status (sleep in progress, restoring, etc.)
	InstanceStatus string `json:"instance_status,omitempty"` // from Vultr List/Get (active/stopped/absent)
	LastError      string `json:"last_error,omitempty"`
}

// StatusView is a lightweight view returned by /api/status for periodic frontend refresh
// Kept in domain for now so both API and scheduler can share the shape.
type StatusView struct {
	InstanceID        string `json:"instance_id"`
	InstanceStatus    string `json:"instance_status"`
	RuntimeStatus     string `json:"runtime_status"`
	LastSnapshotSec   int64  `json:"last_snapshot_sec"`
	LastSnapshotAt    string `json:"last_snapshot_at"`
	NextTransitionSec int64  `json:"next_transition_sec"`
}

// --------------------------- Helpers ---------------------------

// ParseHM parses time in HH:MM, clamps out-of-range values gracefully.
func ParseHM(s string) (int, int) {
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

// Pick returns the first non-empty string.
func Pick(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// MakeSnapPrefix derives a short snapshot prefix based on instance ID.
func MakeSnapPrefix(instanceID string) string {
	h := sha1.Sum([]byte(instanceID))
	return fmt.Sprintf("sched-%x", h[:6])
}

// ParseVultrTime parses known Vultr time formats to time.Time.
func ParseVultrTime(s string) time.Time {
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

// ValidateWindows validates the given window definitions.
func ValidateWindows(wins []Window) error {
	// strict HH:MM
	parseStrict := func(s string) (int, int, error) {
		if len(s) != 5 || s[2] != ':' {
			return 0, 0, fmt.Errorf("invalid time %q (want HH:MM)", s)
		}
		h, err1 := strconv.Atoi(s[0:2])
		m, err2 := strconv.Atoi(s[3:5])
		if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
			return 0, 0, fmt.Errorf("invalid time %q (HH:MM 00-23:00-59)", s)
		}
		return h, m, nil
	}
	expandDays := func(expr string) (map[int]bool, error) {
		days := map[int]bool{}
		e := strings.TrimSpace(expr)
		if e == "" || e == "*" {
			for d := 0; d <= 6; d++ {
				days[d] = true
			}
			return days, nil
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
					return nil, fmt.Errorf("invalid days token %q", p)
				}
				a, errA := strconv.Atoi(strings.TrimSpace(ab[0]))
				b, errB := strconv.Atoi(strings.TrimSpace(ab[1]))
				if errA != nil || errB != nil || a < 0 || a > 6 || b < 0 || b > 6 {
					return nil, fmt.Errorf("invalid days range %q", p)
				}
				if a <= b {
					for d := a; d <= b; d++ {
						days[d] = true
					}
				} else {
					for d := a; d <= 6; d++ {
						days[d] = true
					}
					for d := 0; d <= b; d++ {
						days[d] = true
					}
				}
			} else {
				d, err := strconv.Atoi(p)
				if err != nil || d < 0 || d > 6 {
					return nil, fmt.Errorf("invalid day %q", p)
				}
				days[d] = true
			}
		}
		if len(days) == 0 {
			return nil, fmt.Errorf("no days selected")
		}
		return days, nil
	}

	perDay := make(map[int][][2]int)
	for i, w := range wins {
		sh, sm, err := parseStrict(w.Start)
		if err != nil {
			return fmt.Errorf("window %d: %v", i+1, err)
		}
		eh, em, err := parseStrict(w.End)
		if err != nil {
			return fmt.Errorf("window %d: %v", i+1, err)
		}
		start := sh*60 + sm
		end := eh*60 + em
		if start == end {
			return fmt.Errorf("window %d: start equals end", i+1)
		}
		days, err := expandDays(w.Days)
		if err != nil {
			return fmt.Errorf("window %d: %v", i+1, err)
		}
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

	for d, ints := range perDay {
		sort.Slice(ints, func(i, j int) bool { return ints[i][0] < ints[j][0] })
		for i := 1; i < len(ints); i++ {
			prev := ints[i-1]
			cur := ints[i]
			if cur[0] < prev[1] {
				return fmt.Errorf("overlapping windows on weekday %d between %02d:%02d-%02d:%02d and %02d:%02d-%02d:%02d",
					d,
					prev[0]/60, prev[0]%60, prev[1]/60, prev[1]%60,
					cur[0]/60, cur[0]%60, cur[1]/60, cur[1]%60)
			}
		}
	}
	return nil
}

// JSONMarshal is a small helper to JSON encode in templates.
func JSONMarshal(v interface{}) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}
