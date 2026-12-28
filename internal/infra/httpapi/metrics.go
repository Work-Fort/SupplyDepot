// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/Work-Fort/SupplyDepot/internal/app"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// Metrics is the registry behind GET /metrics, shared by the listeners.
type Metrics struct {
	registry *prometheus.Registry
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec

	// The series that allot-hub's dashboards read.
	hubRequests *prometheus.CounterVec
	hubIngested map[string]prometheus.Counter
}

// hubPaths are the routes that allot-hub's request counter names.
var hubPaths = []string{"/v1/health", "/v1/ingest", "/v1/pools", "/v1/status", "/v1/budget", "/v1/select", "/metrics"}

// NewMetrics returns the service's metrics. keysRefreshed says when the OIDC
// keys were last fetched, and is nil without an issuer; directoryChecked when
// Hive last confirmed its directory, and is nil without a Hive.
func NewMetrics(version string, health *app.Health, keysRefreshed, directoryChecked func() time.Time) *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "supply_depot_http_requests_total",
			Help: "HTTP requests answered, by route and status.",
		}, []string{"route", "status"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "supply_depot_http_request_duration_seconds",
			Help: "Time to answer an HTTP request, by route.",
		}, []string{"route"}),
	}
	m.registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.requests,
		m.duration,
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name:        "supply_depot_build_info",
			Help:        "Always 1, with the running version.",
			ConstLabels: prometheus.Labels{"version": version},
		}, func() float64 { return 1 }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "supply_depot_database_up",
			Help: "Whether the database answers.",
		}, func() float64 {
			if health.OK(context.Background()) {
				return 1
			}
			return 0
		}),
	)
	m.hubRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "allot_hub_requests_total",
		Help: "Requests answered, by route and status.",
	}, []string{"route", "status"})
	m.hubIngested = map[string]prometheus.Counter{}
	m.registry.MustRegister(m.hubRequests, prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "allot_hub_database_up",
		Help: "Whether the hub's database answers.",
	}, func() float64 {
		if health.OK(context.Background()) {
			return 1
		}
		return 0
	}))
	for name, help := range map[string]string{
		"ingested_messages": "Responses pushes stored anew.",
		"ingested_readings": "Plan readings pushes stored anew.",
		"ingested_limits":   "Limits hit that pushes stored anew.",
		"duplicate_items":   "Items pushed that the hub already had.",
		"refused_items":     "Items refused as malformed.",
	} {
		c := prometheus.NewCounter(prometheus.CounterOpts{Name: "allot_hub_" + name + "_total", Help: help})
		m.registry.MustRegister(c)
		m.hubIngested[name] = c
	}
	for _, last := range []struct {
		name, help string
		at         func() time.Time
	}{
		{"supply_depot_oidc_keys_refreshed_timestamp_seconds", "When the OIDC issuer's keys were last fetched; 0 when never.", keysRefreshed},
		{"supply_depot_hive_directory_checked_timestamp_seconds", "When Hive last confirmed its team directory; 0 when never.", directoryChecked},
	} {
		if last.at == nil {
			continue
		}
		m.registry.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: last.name, Help: last.help}, func() float64 {
			if t := last.at(); !t.IsZero() {
				return float64(t.Unix())
			}
			return 0
		}))
	}
	return m
}

func (m *Metrics) ingested(c domain.IngestCount) {
	for name, n := range map[string]int{
		"ingested_messages": c.Messages, "ingested_readings": c.Readings, "ingested_limits": c.Limits,
		"duplicate_items": c.Duplicates, "refused_items": c.Refused,
	} {
		m.hubIngested[name].Add(float64(n))
	}
}

// metrics serves every series. Those of each pool name accounts, so only a
// caller who may read the pools gets them.
func (a *API) metrics(auth Authenticator) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		all := prometheus.Gatherers{a.Metrics.registry}
		if a.Hub != nil {
			if answer, err := a.Hub.Pools(r.Context()); err == nil {
				pools := prometheus.NewRegistry()
				pools.MustRegister(&poolCollector{answer, a.readsPools(auth, r)})
				all = append(all, pools)
			}
		}
		promhttp.HandlerFor(all, promhttp.HandlerOpts{}).ServeHTTP(w, r)
	})
}

func (a *API) readsPools(auth Authenticator, r *http.Request) bool {
	p, err := auth(r)
	if err != nil {
		return false
	}
	refused, err := a.Access.Refused(r.Context(), p, domain.CapPools)
	return err == nil && len(refused) == 0
}

var (
	poolLabels    = []string{"pool", "provider", "account"}
	poolsDesc     = prometheus.NewDesc("allot_hub_pools", "Pools (an account of a plan) the hub knows.", nil, nil)
	headroomDesc  = prometheus.NewDesc("allot_hub_pool_headroom_percent", "Percent left on the pool's tightest window; no sample while it isn't known.", poolLabels, nil)
	limitedDesc   = prometheus.NewDesc("allot_hub_pool_limited", "Whether the pool hit its limit and hasn't been let go of it.", poolLabels, nil)
	ageDesc       = prometheus.NewDesc("allot_hub_pool_age_seconds", "Seconds since the pool's newest reading.", poolLabels[:1], nil)
	freshPoolDesc = prometheus.NewDesc("allot_hub_pool_fresh", "Whether the pool was read recently enough to route work by.", poolLabels[:1], nil)
)

// poolCollector has the series of one answer about the pools.
type poolCollector struct {
	answer *app.PoolsAnswer
	each   bool
}

func (c *poolCollector) Describe(ch chan<- *prometheus.Desc) { prometheus.DescribeByCollect(c, ch) }

func (c *poolCollector) Collect(ch chan<- prometheus.Metric) {
	gauge := func(d *prometheus.Desc, v float64, labels ...string) {
		for i := range labels {
			labels[i] = strings.ToValidUTF8(labels[i], "\uFFFD")
		}
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, labels...)
	}
	flag := map[bool]float64{true: 1}
	gauge(poolsDesc, float64(len(c.answer.Pools)))
	if !c.each {
		return
	}
	for _, p := range c.answer.Pools {
		if p.HeadroomKnown() {
			gauge(headroomDesc, p.Headroom, p.ID, p.Provider, p.Account)
		}
		gauge(limitedDesc, flag[p.Limited], p.ID, p.Provider, p.Account)
		gauge(ageDesc, float64(c.answer.At-p.UpdatedAt)/1000, p.ID)
		gauge(freshPoolDesc, flag[p.Fresh], p.ID)
	}
}

// count records what mux answers. The route label is the pattern that matched,
// so requests for made-up paths can't add series.
func (m *Metrics) count(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		_, route := mux.Handler(r)
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		mux.ServeHTTP(rec, r)
		m.requests.WithLabelValues(route, strconv.Itoa(rec.status)).Inc()
		path := r.URL.Path
		if !slices.Contains(hubPaths, path) {
			path = "other"
		}
		m.hubRequests.WithLabelValues(path, strconv.Itoa(rec.status)).Inc()
		m.duration.WithLabelValues(route).Observe(time.Since(start).Seconds())
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if !r.wrote {
		r.status, r.wrote = code, true
	}
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the connection.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
