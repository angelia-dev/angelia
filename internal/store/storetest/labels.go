package storetest

import (
	"maps"
	"testing"

	"github.com/angelia-dev/angelia/internal/store"
)

// Owner labels of sinks and subscriptions (angelia-dev/spec#8): stored on
// create and update, read back by every read, {} for a row without any.
func testOwnerLabels(t *testing.T, open opener) {
	s := open(t)
	seed(t, s) // k1, s1 and s2 have no labels
	ctx := t.Context()
	team := map[string]string{"team": "ci", "app.example.com/tier": "a b"}
	must(t, s.CreateSink(ctx, store.Sink{ID: "k2", Kind: "webhook", ConfigEncrypted: []byte(`{}`), Name: "hook", ManagedBy: store.ManagedByAPI, Labels: team}))
	must(t, s.CreateSubscription(ctx, store.Subscription{ID: "s3", SinkID: "k2", Name: "sub", ManagedBy: store.ManagedByAPI, Labels: team}))

	check := func(what string, got, want map[string]string) {
		t.Helper()
		if got == nil || !maps.Equal(got, want) {
			t.Errorf("%s labels = %#v, want %#v", what, got, want)
		}
	}
	k, err := s.GetSink(ctx, "k1")
	must(t, err)
	check("unlabelled sink", k.Labels, map[string]string{})
	sub, err := s.GetSubscription(ctx, "s1")
	must(t, err)
	check("unlabelled subscription", sub.Labels, map[string]string{})

	k, err = s.SinkByName(ctx, "hook")
	must(t, err)
	check("sink by name", k.Labels, team)
	ks, err := s.ListNamedSinks(ctx, "", "", 10)
	must(t, err)
	if len(ks) != 1 {
		t.Fatalf("named sinks = %+v", ks)
	}
	check("named sinks", ks[0].Labels, team)
	sub, err = s.SubscriptionByName(ctx, "sub")
	must(t, err)
	check("subscription by name", sub.Labels, team)
	subs, err := s.ListNamedSubscriptions(ctx, "", "", 10)
	must(t, err)
	if len(subs) != 1 {
		t.Fatalf("named subscriptions = %+v", subs)
	}
	check("named subscriptions", subs[0].Labels, team)
	subs, err = s.SubscriptionsBySink(ctx, "k2")
	must(t, err)
	if len(subs) != 1 {
		t.Fatalf("subscriptions by sink = %+v", subs)
	}
	check("subscriptions by sink", subs[0].Labels, team)

	other := map[string]string{"team": "web"}
	must(t, s.InConfigTx(ctx, func(tx store.ConfigTx) error {
		ks, err := tx.ListManagedSinks(ctx, store.ManagedByAPI)
		if err != nil {
			return err
		}
		for _, k := range ks {
			if k.ID == "k2" {
				check("managed sinks", k.Labels, team)
			}
		}
		subs, err := tx.ListManagedSubscriptions(ctx, store.ManagedByAPI)
		if err != nil {
			return err
		}
		for _, sub := range subs {
			if sub.ID == "s3" {
				check("managed subscriptions", sub.Labels, team)
			}
		}
		if err := tx.UpdateSink(ctx, store.Sink{ID: "k2", Kind: "webhook", ConfigEncrypted: []byte(`{}`), Labels: other}); err != nil {
			return err
		}
		if err := tx.UpdateSubscription(ctx, store.Subscription{ID: "s3", SinkID: "k2", Labels: other}); err != nil {
			return err
		}
		// nil clears them
		return tx.UpdateSubscription(ctx, store.Subscription{ID: "s1", SinkID: "k1"})
	}))
	k, err = s.GetSink(ctx, "k2")
	must(t, err)
	check("updated sink", k.Labels, other)
	sub, err = s.GetSubscription(ctx, "s3")
	must(t, err)
	check("updated subscription", sub.Labels, other)
	all, err := s.ListSubscriptions(ctx)
	must(t, err)
	for _, sub := range all {
		want := map[string]string{}
		if sub.ID == "s3" {
			want = other
		}
		check("subscription "+sub.ID, sub.Labels, want)
	}
}
