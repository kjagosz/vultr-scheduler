package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// PromMetrics implements domain.Metrics using Prometheus collectors.
type PromMetrics struct {
	mActions   *prometheus.CounterVec
	mSnapHisto prometheus.Histogram
	mErrors    *prometheus.CounterVec
}

// New creates and registers Prometheus metrics with fixed names compatible with existing dashboard.
func New() *PromMetrics {
	mActions := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "vultr_scheduler_actions_total",
		Help: "Count of actions executed",
	}, []string{"action"})
	mSnapHisto := prometheus.NewHistogram(prometheus.HistogramOpts{
		Name:    "vultr_scheduler_snapshot_duration_seconds",
		Help:    "Duration of snapshot creation",
		Buckets: prometheus.ExponentialBuckets(5, 1.6, 10),
	})
	mErrors := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "vultr_scheduler_errors_total",
		Help: "Count of errors by component",
	}, []string{"where"})

	prometheus.MustRegister(mActions, mSnapHisto, mErrors)
	return &PromMetrics{mActions: mActions, mSnapHisto: mSnapHisto, mErrors: mErrors}
}

func (m *PromMetrics) IncAction(action string)                   { m.mActions.WithLabelValues(action).Inc() }
func (m *PromMetrics) ObserveSnapshotDuration(s float64)         { m.mSnapHisto.Observe(s) }
func (m *PromMetrics) IncError(where string)                      { m.mErrors.WithLabelValues(where).Inc() }
func (m *PromMetrics) Handler() http.Handler                      { return promhttp.Handler() }
