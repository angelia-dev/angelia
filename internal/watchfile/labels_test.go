package watchfile

import (
	"maps"
	"strings"
	"testing"

	"github.com/angelia-dev/angelia/internal/store"
)

// Sinks and subscriptions take optional owner labels with the rules of a
// watch's labels; {} when absent (angelia-dev/spec#8).
func TestOwnerLabelsParsed(t *testing.T) {
	f := mustParse(t, base+`sinks:
  - {name: s, kind: webhook, config: {url: 'https://h.example.org/x'}, labels: {team: ci, app.example.com/tier: "1"}}
  - {name: bare, kind: webhook, config: {url: 'https://h.example.org/y'}}
subscriptions:
  - {name: x, sink: s, labels: {team: ci}, filter: {labels: {team: platform}}}
  - {name: y, sink: s, labels: null}
`)
	if !maps.Equal(f.Sinks[0].Labels, map[string]string{"team": "ci", "app.example.com/tier": "1"}) || f.Sinks[1].Labels == nil || len(f.Sinks[1].Labels) != 0 {
		t.Errorf("sink labels %v %v", f.Sinks[0].Labels, f.Sinks[1].Labels)
	}
	if !maps.Equal(f.Subscriptions[0].Labels, map[string]string{"team": "ci"}) || f.Subscriptions[0].Filter.Labels["team"] != "platform" ||
		f.Subscriptions[1].Labels == nil || len(f.Subscriptions[1].Labels) != 0 {
		t.Errorf("subscription labels %v %v", f.Subscriptions[0].Labels, f.Subscriptions[1].Labels)
	}

	_, err := Parse([]byte(base+`sinks:
  - {name: s, kind: webhook, config: {url: 'https://h.example.org/x'}, labels: {-bad: x}}
subscriptions:
  - {name: x, sink: s, labels: [team]}
`), "w.yaml", opts(t))
	if err == nil || !strings.Contains(err.Error(), "sinks[0].labels.-bad: invalid label key") || !strings.Contains(err.Error(), "subscriptions[0].labels") {
		t.Errorf("err = %v", err)
	}
}

// Changing only the owner labels updates the rows in place.
func TestOwnerLabelsApplied(t *testing.T) {
	st := openStore(t)
	mustApply(t, st, twoWatches)
	labelled := strings.NewReplacer(
		"secret_env: S}}", "secret_env: S}, labels: {team: ci}}",
		"{name: all, sink: hook}", "{name: all, sink: hook, labels: {team: ci}}",
	).Replace(twoWatches)
	plan := mustApply(t, st, labelled)
	if plan.Count(KindSink, Update) != 1 || plan.Count(KindSubscription, Update) != 1 || plan.Count(KindSubscription, Unchanged) != 1 {
		t.Fatalf("plan:\n%s", plan)
	}
	s := snap(t, st, store.ManagedByFile)
	if s.sinks[0].Labels["team"] != "ci" {
		t.Errorf("sink %+v", s.sinks[0])
	}
	for _, sub := range s.subs {
		if want := map[string]string{"all": "ci"}[sub.Name]; sub.Labels["team"] != want {
			t.Errorf("subscription %s labels %v", sub.Name, sub.Labels)
		}
	}
	if plan := mustApply(t, st, labelled); plan.Count(KindSink, Unchanged) != 1 || plan.Count(KindSubscription, Unchanged) != 2 {
		t.Fatalf("second apply:\n%s", plan)
	}
}
