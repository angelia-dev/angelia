package apply

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Selector is the label scope of --prune: every pair must match.
type Selector map[string]string

// ParseSelector parses -l values, each one key=value.
func ParseSelector(vals []string) (Selector, error) {
	sel := Selector{}
	for _, v := range vals {
		k, val, ok := strings.Cut(v, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("-l %q: want key=value", v)
		}
		if prev, dup := sel[k]; dup && prev != val {
			return nil, fmt.Errorf("-l: label %q given twice with different values", k)
		}
		sel[k] = val
	}
	return sel, nil
}

// Matches reports whether labels carry every pair of the selector.
func (s Selector) Matches(labels map[string]string) bool {
	for k, v := range s {
		if got, ok := labels[k]; !ok || got != v {
			return false
		}
	}
	return true
}

// String formats the selector as sorted key=value pairs.
func (s Selector) String() string {
	parts := make([]string, 0, len(s))
	for _, k := range sortedKeys(s) {
		parts = append(parts, k+"="+s[k])
	}
	return strings.Join(parts, ",")
}

// InScope counts the file's objects of kind k (Sink, Watch or Subscription)
// whose owner labels match sel.
func (s *Set) InScope(k int, sel Selector) int {
	n := 0
	for _, o := range s.Objects[k] {
		if sel.Matches(o.Labels) {
			n++
		}
	}
	return n
}

// EmptyScope returns a note for each kind that plan would prune although
// the files hold no object of that kind in the scope: an empty file, a wrong
// -f or -l, or a file that labels only its sinks would otherwise delete
// every API object of that kind in the scope. It is empty when the plan is
// safe.
func EmptyScope(plan [NumKinds][]string, set *Set, sel Selector) []string {
	var out []string
	for k := range plan {
		if len(plan[k]) > 0 && set.InScope(k, sel) == 0 {
			out = append(out, fmt.Sprintf("the files hold no %s with the labels %s, but --prune would delete %s %s", Kinds()[k].Name, sel, countOf(len(plan[k]), Kinds()[k].Name), strings.Join(plan[k], ", ")))
		}
	}
	return out
}

func countOf(n int, name string) string {
	if n == 1 {
		return "1 " + name
	}
	if strings.HasSuffix(name, "ch") {
		return fmt.Sprintf("%d %ses", n, name)
	}
	return fmt.Sprintf("%d %ss", n, name)
}

// OutOfScope returns the warnings about objects in the files that lack the
// scope's labels: they are applied, but a prune with this scope never
// deletes them. Watches get a line each. Sinks and subscriptions without
// labels get one line per kind: their owner labels are new, so files written
// before them would otherwise warn about every one of them.
func (s *Set) OutOfScope(sel Selector) []string {
	var out []string
	for k := range s.Objects {
		var unlabelled []string
		for _, o := range s.Objects[k] {
			switch {
			case sel.Matches(o.Labels):
			case k != Watch && len(o.Labels) == 0:
				unlabelled = append(unlabelled, o.Name)
			default:
				out = append(out, fmt.Sprintf("%s: %s %q: its labels lack %s, so --prune with this scope will never delete it", o.Origin, Kinds()[k].Name, o.Name, sel))
			}
		}
		if len(unlabelled) > 0 {
			out = append(out, fmt.Sprintf("%s without labels (%s): add labels: {%s} to let --prune manage them", countOf(len(unlabelled), Kinds()[k].Name), strings.Join(unlabelled, ", "), labelsYAML(sel)))
		}
	}
	return out
}

func labelsYAML(sel Selector) string {
	parts := make([]string, 0, len(sel))
	for _, k := range sortedKeys(sel) {
		parts = append(parts, k+": "+sel[k])
	}
	return strings.Join(parts, ", ")
}

// Resource is a sink, watch or subscription as the API returned it.
type Resource = map[string]any

// Current is what the server has, per kind: name -> resource.
type Current [NumKinds]map[string]Resource

// Labels returns the string values of a decoded labels object.
func Labels(v any) map[string]string {
	m, _ := v.(map[string]any)
	out := map[string]string{}
	for k, x := range m {
		if s, ok := x.(string); ok {
			out[k] = s
		}
	}
	return out
}

func byAPI(r Resource) bool { return r["managed_by"] == "api" }

// Prunable reports whether a sink, watch or subscription may be pruned:
// managed by the API and in the scope by its owner labels (labels, never a
// subscription's filter.labels). Objects managed by the watch file are never
// pruned.
func Prunable(r Resource, sel Selector) bool {
	return byAPI(r) && sel.Matches(Labels(r["labels"]))
}

// Prune returns, per kind, the sorted names of the objects --prune deletes:
// prunable and not in the files. A sink that a subscription still uses after
// the apply and the prune is left out (Kept reports it), so the deletes,
// subscriptions first, then watches, then sinks, do not fail on it.
func Prune(cur Current, set *Set, sel Selector) [NumKinds][]string {
	var out [NumKinds][]string
	for k := range cur {
		for _, name := range sortedKeys(cur[k]) {
			if !set.Has(k, name) && Prunable(cur[k][name], sel) {
				out[k] = append(out[k], name)
			}
		}
	}
	users := sinkUsers(cur, set, out[Subscription])
	out[Sink] = slices.DeleteFunc(out[Sink], func(name string) bool { return len(users[name]) > 0 })
	return out
}

// sinkUsers maps each sink name to the sorted subscriptions that use it after
// the apply and the deletion of the subscriptions pruned: those of the files,
// and those of the server that are not in the files and not pruned.
func sinkUsers(cur Current, set *Set, pruned []string) map[string][]string {
	users := map[string][]string{}
	for _, o := range set.Objects[Subscription] {
		users[o.Sink] = append(users[o.Sink], o.Name)
	}
	for _, name := range sortedKeys(cur[Subscription]) {
		if set.Has(Subscription, name) || slices.Contains(pruned, name) {
			continue
		}
		sink, _ := cur[Subscription][name]["sink"].(string)
		users[sink] = append(users[sink], name)
	}
	for k := range users {
		sort.Strings(users[k])
	}
	return users
}

// Kept lists the API objects a prune leaves alone although they may be left
// over, each with a note on why and how to delete it by hand:
//   - a subscription not in the files, without owner labels, whose
//     filter.labels match the scope (filter.labels select events; they do
//     not say who owns it);
//   - a sink in the scope and not in the files that a subscription still
//     uses (deleting it would fail with sink-in-use);
//   - a sink out of the scope, not in the files and unused after the prune,
//     that a subscription in the scope used before it. Unused sinks of
//     other teams are not listed.
func Kept(cur Current, set *Set, sel Selector) []Change {
	var out []Change
	plan := Prune(cur, set, sel)
	users := sinkUsers(cur, set, plan[Subscription])
	usedInScope := map[string]bool{}
	for _, name := range sortedKeys(cur[Subscription]) {
		s := cur[Subscription][name]
		if Prunable(s, sel) {
			sink, _ := s["sink"].(string)
			usedInScope[sink] = true
		}
		f, _ := s["filter"].(map[string]any)
		if byAPI(s) && !set.Has(Subscription, name) && len(Labels(s["labels"])) == 0 && sel.Matches(Labels(f["labels"])) {
			out = append(out, Change{
				Kind: "subscription", Name: name, Change: ChangeKept,
				Note: fmt.Sprintf("not pruned: its filter.labels match the scope, but they select events; it has no owner labels. If it is yours, add labels %s or run: angelia sub delete %s", sel, name),
			})
		}
	}
	for _, name := range sortedKeys(cur[Sink]) {
		k := cur[Sink][name]
		if !byAPI(k) || set.Has(Sink, name) {
			continue
		}
		switch {
		case Prunable(k, sel) && len(users[name]) > 0:
			out = append(out, Change{
				Kind: "sink", Name: name, Change: ChangeKept,
				Note: fmt.Sprintf("not pruned: subscription %s still uses it; once it does not, run: angelia sink delete %s", strings.Join(users[name], ", "), name),
			})
		case !Prunable(k, sel) && len(users[name]) == 0 && usedInScope[name]:
			out = append(out, Change{
				Kind: "sink", Name: name, Change: ChangeKept,
				Note: fmt.Sprintf("not pruned: a subscription in the scope used it and none does now, but its owner labels lack %s; if it is yours, run: angelia sink delete %s", sel, name),
			})
		}
	}
	return out
}

// Changes in the report.
const (
	ChangeCreated   = "created"
	ChangeUpdated   = "updated"
	ChangeUnchanged = "unchanged"
	ChangeDeleted   = "deleted"
	ChangeGone      = "gone"    // a prune candidate someone else deleted first
	ChangeKept      = "kept"    // a prune candidate left alone
	ChangeSkipped   = "skipped" // not deleted because the prune stopped
	ChangeFailed    = "failed"
)

// Change is one line of the report.
type Change struct {
	Kind   string      `json:"kind"`
	Name   string      `json:"name"`
	Change string      `json:"change"`
	Diff   []FieldDiff `json:"diff,omitempty"`
	Note   string      `json:"note,omitempty"`
	Error  string      `json:"error,omitempty"`
}

// FieldDiff is one changed write key, as a dotted path; null is absent.
type FieldDiff struct {
	Path string `json:"path"`
	Old  any    `json:"old"`
	New  any    `json:"new"`
}

// Report is the result of a run.
type Report struct {
	DryRun  bool     `json:"dry_run"`
	Changes []Change `json:"changes"`
}

// Count returns the number of changes of one kind.
func (r *Report) Count(change string) int {
	n := 0
	for _, c := range r.Changes {
		if c.Change == change {
			n++
		}
	}
	return n
}

// Summary is the count line: created, updated, unchanged and deleted always,
// the others when they occur.
func (r *Report) Summary() string {
	var parts []string
	order := []string{ChangeCreated, ChangeUpdated, ChangeUnchanged, ChangeDeleted, ChangeGone, ChangeKept, ChangeSkipped, ChangeFailed}
	for i, ch := range order {
		if n := r.Count(ch); n > 0 || i < 4 {
			parts = append(parts, fmt.Sprintf("%d %s", n, ch))
		}
	}
	s := strings.Join(parts, ", ")
	if r.DryRun {
		s += " (dry run: nothing was written)"
	}
	return s
}

// DiffWriteKeys compares the write keys of two resources, flattened to
// dotted paths and sorted.
func DiffWriteKeys(old, cur Resource, keys []string) []FieldDiff {
	a, b := map[string]any{}, map[string]any{}
	for _, k := range keys {
		flatten(a, k, old[k])
		flatten(b, k, cur[k])
	}
	paths := sortedKeys(a)
	for p := range b {
		if _, ok := a[p]; !ok {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	var out []FieldDiff
	for _, p := range paths {
		if CompactJSON(a[p]) != CompactJSON(b[p]) {
			out = append(out, FieldDiff{Path: p, Old: a[p], New: b[p]})
		}
	}
	return out
}

// flatten stores the leaves of v under dotted paths. A null leaf is absent.
func flatten(dst map[string]any, path string, v any) {
	if m, ok := v.(map[string]any); ok {
		for _, k := range sortedKeys(m) {
			flatten(dst, path+"."+k, m[k])
		}
		return
	}
	if v != nil {
		dst[path] = v
	}
}

// CompactJSON renders a value of the report; an absent one is "(none)".
func CompactJSON(v any) string {
	if v == nil {
		return "(none)"
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}
