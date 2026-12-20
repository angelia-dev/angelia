package config

import (
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// History is the history section: how long the event history is kept.
type History struct {
	// Retention is how long events, and their delivered and dead
	// deliveries, are kept before the housekeeping job prunes them. 0 keeps
	// them forever (history.retention: 0 or off). Default
	// DefaultHistoryRetention.
	Retention Retention `yaml:"retention"`
}

// Retention defaults and bounds.
const (
	// DefaultHistoryRetention is the 90 days the OpenAPI specification
	// documents for GET /v1/events.
	DefaultHistoryRetention = 90 * 24 * time.Hour
	// MinHistoryRetention is the shortest retention: a shorter one would
	// prune events that consumers still page through or replay the same day.
	MinHistoryRetention = 24 * time.Hour
)

// Retention is a duration in the YAML file: a Go duration string such as
// 2160h, or 0 or off to turn the pruning off (then Duration is 0).
type Retention struct {
	Duration time.Duration
}

// Off reports whether the pruning is off.
func (r Retention) Off() bool { return r.Duration == 0 }

// String is the duration, or "off".
func (r Retention) String() string {
	if r.Off() {
		return "off"
	}
	return r.Duration.String()
}

// UnmarshalYAML accepts a Go duration string, 0 and off.
func (r *Retention) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: history.retention: want a duration such as 2160h, or 0 or off", n.Line)
	}
	v := strings.TrimSpace(n.Value)
	if v == "0" || strings.EqualFold(v, "off") {
		r.Duration = 0
		return nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fmt.Errorf("line %d: history.retention %q: want a duration such as 2160h (90 days; the unit d is not accepted), or 0 or off", n.Line, n.Value)
	}
	r.Duration = d
	return nil
}

func (h History) validate(bad func(string, ...any)) {
	switch d := h.Retention.Duration; {
	case d < 0:
		bad("history.retention %s: must not be negative (0 or off keeps the history forever)", d)
	case d > 0 && d < MinHistoryRetention:
		bad("history.retention %s: must be at least 24h, or 0 or off to keep the history forever", d)
	}
}
