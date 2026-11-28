// Package metrics is a small Prometheus-compatible registry for the Delta
// server. It follows the conventions of the client's METRICS.md: a fixed
// allow-list of metric names, bounded labels, a series cap per metric, finite
// values only and nothing identifying. It has no third-party dependencies.
//
// A nil *Registry is valid and every method on it is a no-op, so callers can
// record unconditionally and the exporter can simply be switched off.
package metrics

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Kind is the Prometheus metric type.
type Kind int

const (
	Counter Kind = iota
	Gauge
	Summary
)

func (k Kind) String() string {
	switch k {
	case Counter:
		return "counter"
	case Gauge:
		return "gauge"
	default:
		return "summary"
	}
}

// Def declares one metric.
type Def struct {
	Name      string
	Kind      Kind
	Help      string
	Labels    []string // the only label names a call may use, in output order
	MaxSeries int      // label combinations kept; 0 means DefaultMaxSeries
}

// Guard rails (same numbers as the client exporter, except per-metric caps).
const (
	MaxLabels        = 4
	MaxLabelLen      = 32
	DefaultMaxSeries = 50
)

type series struct {
	values []string // label values, in Def.Labels order
	value  float64  // counter / gauge
	sum    float64  // summary
	count  uint64   // summary
}

type metric struct {
	def    Def
	series map[string]*series
}

// Registry holds every metric.
type Registry struct {
	version string
	start   time.Time

	mu      sync.Mutex
	metrics map[string]*metric

	hookMu sync.Mutex // serialises scrapes so slow hooks cannot pile up
	hooks  []func()
}

// New creates a registry for a server build identified by version.
func New(version string) *Registry {
	r := &Registry{
		version: version,
		start:   time.Now(),
		metrics: make(map[string]*metric, len(Defs)),
	}
	for _, d := range Defs {
		if d.MaxSeries == 0 {
			d.MaxSeries = DefaultMaxSeries
		}
		r.metrics[d.Name] = &metric{def: d, series: make(map[string]*series)}
	}
	return r
}

// validLabelValue reports whether s is 1-32 characters from [A-Za-z0-9_.-].
func validLabelValue(s string) bool {
	if len(s) == 0 || len(s) > MaxLabelLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '_', c == '.', c == '-':
		default:
			return false
		}
	}
	return true
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// get returns the series for the call, creating it if allowed. The caller
// holds r.mu. It returns nil when the call must be dropped: unknown metric,
// wrong kind, bad labels or the series cap is reached.
func (r *Registry) get(name string, kind Kind, labels []string) *series {
	m := r.metrics[name]
	if m == nil || m.def.Kind != kind {
		return nil
	}
	if len(labels)%2 != 0 || len(labels)/2 > MaxLabels || len(labels)/2 != len(m.def.Labels) {
		return nil
	}
	values := make([]string, len(m.def.Labels))
	seen := 0
	for i := 0; i < len(labels); i += 2 {
		idx := -1
		for j, want := range m.def.Labels {
			if want == labels[i] {
				idx = j
				break
			}
		}
		// unknown label name, repeated label name or invalid value: drop the whole call
		if idx < 0 || values[idx] != "" || !validLabelValue(labels[i+1]) {
			return nil
		}
		values[idx] = labels[i+1]
		seen++
	}
	if seen != len(m.def.Labels) {
		return nil
	}
	key := strings.Join(values, "\x00")
	if s, ok := m.series[key]; ok {
		return s
	}
	if len(m.series) >= m.def.MaxSeries {
		return nil
	}
	s := &series{values: values}
	m.series[key] = s
	return s
}

// Inc adds 1 to a counter. labels are alternating name, value pairs.
func (r *Registry) Inc(name string, labels ...string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.get(name, Counter, labels); s != nil {
		s.value++
	}
}

// SetGauge sets a gauge. NaN and infinite values are dropped.
func (r *Registry) SetGauge(name string, v float64, labels ...string) {
	if r == nil || !finite(v) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.get(name, Gauge, labels); s != nil {
		s.value = v
	}
}

// AddGauge adds delta (which may be negative) to a gauge.
func (r *Registry) AddGauge(name string, delta float64, labels ...string) {
	if r == nil || !finite(delta) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.get(name, Gauge, labels); s != nil {
		s.value += delta
	}
}

// Observe records one observation in a summary. Negative, NaN and infinite
// values are dropped.
func (r *Registry) Observe(name string, v float64, labels ...string) {
	if r == nil || !finite(v) || v < 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.get(name, Summary, labels); s != nil {
		s.sum += v
		s.count++
	}
}

// ObserveSince records the seconds elapsed since start.
func (r *Registry) ObserveSince(name string, start time.Time, labels ...string) {
	r.Observe(name, time.Since(start).Seconds(), labels...)
}

// OnScrape registers a function that refreshes gauges. It runs on every
// scrape, before the output is rendered, one scrape at a time.
func (r *Registry) OnScrape(fn func()) {
	if r == nil || fn == nil {
		return
	}
	r.hookMu.Lock()
	r.hooks = append(r.hooks, fn)
	r.hookMu.Unlock()
}

func formatFloat(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func labelString(names, values []string) string {
	if len(names) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, n := range names {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(n)
		b.WriteString(`="`)
		b.WriteString(values[i]) // restricted charset: nothing to escape
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

// Render returns the Prometheus text exposition (version 0.0.4). Scrape
// hooks run first. Counters, gauges and summaries without labels print 0
// until recorded; labelled metrics only show combinations that occurred.
func (r *Registry) Render() string {
	if r == nil {
		return ""
	}
	r.hookMu.Lock()
	defer r.hookMu.Unlock()

	// Written by the exporter itself on every scrape.
	r.SetGauge(ServerInfo, 1, "version", sanitizeVersion(r.version))
	r.SetGauge(StartTime, float64(r.start.Unix()))
	for _, fn := range r.hooks {
		fn()
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	var b strings.Builder
	for _, d := range Defs {
		m := r.metrics[d.Name]
		b.WriteString("# HELP " + d.Name + " " + d.Help + "\n")
		b.WriteString("# TYPE " + d.Name + " " + d.Kind.String() + "\n")

		list := make([]*series, 0, len(m.series))
		for _, s := range m.series {
			list = append(list, s)
		}
		sort.Slice(list, func(i, j int) bool {
			return strings.Join(list[i].values, "\x00") < strings.Join(list[j].values, "\x00")
		})
		if len(list) == 0 && len(d.Labels) == 0 {
			list = []*series{{}}
		}
		for _, s := range list {
			ls := labelString(d.Labels, s.values)
			switch d.Kind {
			case Summary:
				b.WriteString(d.Name + "_sum" + ls + " " + formatFloat(s.sum) + "\n")
				b.WriteString(d.Name + "_count" + ls + " " + strconv.FormatUint(s.count, 10) + "\n")
			default:
				b.WriteString(d.Name + ls + " " + formatFloat(s.value) + "\n")
			}
		}
	}
	return b.String()
}

// sanitizeVersion makes a build version a valid label value.
func sanitizeVersion(v string) string {
	out := make([]byte, 0, len(v))
	for i := 0; i < len(v) && len(out) < MaxLabelLen; i++ {
		c := v[i]
		if validLabelValue(string(c)) {
			out = append(out, c)
		} else {
			out = append(out, '_')
		}
	}
	if len(out) == 0 {
		return "unknown"
	}
	return string(out)
}
