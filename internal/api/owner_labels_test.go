package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/angelia-dev/angelia/internal/store"
)

// Owner labels of sinks and subscriptions (angelia-dev/spec#8, spec
// docs/api.md item 63): written by PUT, returned ({} when none), part of the
// ETag, and filtered on by listSinks and listSubscriptions. They are not a
// subscription's filter.labels.
func TestOwnerLabelsOfSinksAndSubscriptions(t *testing.T) {
	e := newEnv(t)
	e.seedConfig() // ci-webhook and platform-ci, without owner labels
	for _, path := range []string{"/v1/sinks/ci-webhook", "/v1/subscriptions/platform-ci"} {
		if l, ok := e.must(http.StatusOK, e.do("GET", path, tokAdmin, nil)).json(t)["labels"].(map[string]any); !ok || len(l) != 0 {
			t.Errorf("%s: labels = %v, want {}", path, l)
		}
	}

	sink := clone(sinkPut)
	sink["labels"] = map[string]any{"team": "ci"}
	r := e.must(http.StatusOK, e.do("PUT", "/v1/sinks/ci-webhook", tokAdmin, sink))
	if r.Header.Get("Angelia-Change") != "updated" || r.json(t)["labels"].(map[string]any)["team"] != "ci" {
		t.Errorf("sink labels update: %v %s", r.Header, r.Body)
	}
	tag := r.Header.Get("ETag")
	if again := e.must(http.StatusOK, e.do("PUT", "/v1/sinks/ci-webhook", tokAdmin, sink)); again.Header.Get("Angelia-Change") != "unchanged" || again.Header.Get("ETag") != tag {
		t.Errorf("same sink again: %v", again.Header)
	}
	sink["labels"] = map[string]any{"team": "ops"}
	if r := e.must(http.StatusOK, e.do("PUT", "/v1/sinks/ci-webhook", tokAdmin, sink)); r.Header.Get("ETag") == tag {
		t.Error("the sink ETag did not change with its labels")
	}

	// a write token may set them: they are not a secret or a destination
	sub := clone(subscriptionPut)
	sub["labels"] = map[string]any{"team": "ci"}
	r = e.must(http.StatusOK, e.do("PUT", "/v1/subscriptions/platform-ci", tokWrite, sub))
	got := r.json(t)
	if r.Header.Get("Angelia-Change") != "updated" || got["labels"].(map[string]any)["team"] != "ci" ||
		got["filter"].(map[string]any)["labels"].(map[string]any)["team"] != "platform" {
		t.Errorf("subscription labels update: %v %s", r.Header, r.Body)
	}
	sub2 := clone(subscriptionPut)
	sub2["labels"] = map[string]any{"team": "web"}
	e.must(http.StatusCreated, e.do("PUT", "/v1/subscriptions/web-ci", tokWrite, sub2))

	names := func(path string) string {
		t.Helper()
		var out []string
		for _, it := range e.must(http.StatusOK, e.do("GET", path, tokRead, nil)).json(t)["items"].([]any) {
			out = append(out, it.(map[string]any)["name"].(string))
		}
		return strings.Join(out, ",")
	}
	for path, want := range map[string]string{
		"/v1/sinks?label=team=ops":                   "ci-webhook",
		"/v1/sinks?label=team=ci":                    "",
		"/v1/sinks?label=team=ops&kind=webhook":      "ci-webhook",
		"/v1/subscriptions":                          "platform-ci,web-ci",
		"/v1/subscriptions?label=team=ci":            "platform-ci",
		"/v1/subscriptions?label=team=web":           "web-ci",
		"/v1/subscriptions?label=team=ci&label=x=y":  "",
		"/v1/subscriptions?label=team=platform":      "", // filter.labels are not owner labels
		"/v1/subscriptions?label=team=web&sink=nope": "",
	} {
		if got := names(path); got != want {
			t.Errorf("GET %s = %q, want %q", path, got, want)
		}
	}

	bad := clone(sinkPut)
	bad["labels"] = map[string]any{"-x": "y"}
	r = e.must(http.StatusUnprocessableEntity, e.do("PUT", "/v1/sinks/other", tokAdmin, bad))
	if !strings.Contains(string(r.Body), `/labels/-x`) {
		t.Errorf("invalid label key: %s", r.Body)
	}
	e.must(http.StatusBadRequest, e.do("GET", "/v1/subscriptions?label=team", tokRead, nil))
}

// A row without owner labels keeps the ETag it had before labels existed,
// so an upgrade does not invalidate the tags clients hold.
func TestOwnerLabelsKeepOldETags(t *testing.T) {
	k := store.Sink{ID: "K", Name: "n", Kind: "webhook", ConfigEncrypted: []byte(`{"url":"https://x.example"}`)}
	if got, want := sinkETag(k), etagOf("sink", k.ID, k.Name, ownerOf(k), k.Kind, canonicalJSON(k.ConfigEncrypted)); got != want {
		t.Errorf("sink tag %s, want %s", got, want)
	}
	sub := store.Subscription{ID: "S", Name: "n", SinkID: "K", Labels: map[string]string{}}
	if got, want := subscriptionETag(sub), etagOf("subscription", sub.ID, sub.Name, ownerOf(sub), sub.SinkID, canonicalJSON(sub.Filter), canonicalJSON(sub.Policy), sub.Template); got != want {
		t.Errorf("subscription tag %s, want %s", got, want)
	}
	k.Labels = map[string]string{"team": "a"}
	if sinkETag(k) == etagOf("sink", k.ID, k.Name, ownerOf(k), k.Kind, canonicalJSON(k.ConfigEncrypted)) {
		t.Error("labels do not change the sink tag")
	}
}
