package argocdslack

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	paymentsServer = "https://ABC.gr7.us-east-1.eks.amazonaws.com"
	searchServer   = "https://DEF.gr7.us-east-2.eks.amazonaws.com"
)

// hubConfig is one Argo CD on a tools cluster deploying to itself and to
// clusters in other accounts and regions.
func hubConfig(t *testing.T) Config {
	t.Helper()
	cfg, err := LoadConfig(`{
		"channel": "CHUB",
		"owners": {"api": "S123"},
		"links": [{"text": "Logs", "url": "https://grafana.example.com/explore?cluster={telemetry_cluster}&region={region}"}],
		"clusters": [{
			"name": "argocd-t1", "label": "t1 hub", "env": "tools", "region": "us-east-2", "cluster": "tools-cluster",
			"role_arn": "arn:aws:iam::111122223333:role/reader", "namespace": "argocd-t1",
			"argocd_url": "https://argocd.example.com", "enabled": true, "vars": {"telemetry_cluster": "tools"},
			"destinations": [
				{"name": "tools", "server": "https://kubernetes.default.svc"},
				{"name": "payments-prod-use1", "label": "payments in use1-prod", "server": "` + paymentsServer + `/", "cluster": "payments-prod", "region": "us-east-1",
				 "role_arn": "arn:aws:iam::444455556666:role/reader", "env": "prod", "log_lines": true, "vars": {"telemetry_cluster": "payments"}},
				{"name": "search-prod-use2", "server": "` + searchServer + `", "cluster": "search-prod", "role_arn": "arn:aws:iam::444455556666:role/reader", "env": "prod"}
			]
		}]}`)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestDestinationConfig(t *testing.T) {
	cfg := hubConfig(t)
	cl := cfg.Clusters[0]

	pay := cl.ForDest("payments-prod-use1")
	if pay.Name != "argocd-t1" || pay.Where() != "payments-prod-use1" || pay.Env != "prod" || !pay.LogLines {
		t.Fatalf("payments view: %+v", pay)
	}
	if pay.Cluster != "payments-prod" || pay.Region != "us-east-1" || pay.RoleARN != "arn:aws:iam::444455556666:role/reader" {
		t.Fatalf("payments connects to its own cluster: %+v", pay)
	}
	if links := cfg.ResolvedLinks(pay, "api", "apps"); len(links) != 1 || !strings.Contains(links[0].URL, "cluster=payments") || !strings.Contains(links[0].URL, "region=us-east-1") {
		t.Fatalf("links use the destination's vars and region: %+v", links)
	}
	if cl.Vars["telemetry_cluster"] != "tools" {
		t.Fatal("ForDest must not change the cluster's own vars")
	}
	if pay.Shown() != "payments in use1-prod" || cl.Shown() != "t1 hub" || cl.ForDest("tools").Shown() != "tools" {
		t.Fatalf("labels: %q %q %q", pay.Shown(), cl.Shown(), cl.ForDest("tools").Shown())
	}

	if search := cl.ForDest("search-prod-use2"); search.Region != "us-east-2" || search.Cluster != "search-prod" {
		t.Fatalf("a destination without a region takes the cluster's: %+v", search)
	}
	if tools := cl.ForDest("tools"); tools.Cluster != "tools-cluster" || tools.Where() != "tools" || tools.Env != "tools" {
		t.Fatalf("a destination without a cluster reads through the Argo CD's own: %+v", tools)
	}
	if other := cl.ForDest("nope"); other.Where() != "argocd-t1" || other.Cluster != "tools-cluster" {
		t.Fatalf("unknown destinations leave the cluster as it is: %+v", other)
	}

	for _, tc := range []struct{ server, name, want string }{
		{paymentsServer, "", "payments-prod-use1"},
		{paymentsServer + "/", "", "payments-prod-use1"},
		{"", "search-prod-use2", "search-prod-use2"},
		{"https://kubernetes.default.svc", "", "tools"},
		{"https://other.example.com", "", ""},
		{"", "", ""},
	} {
		if got := cl.DestFor(tc.server, tc.name); got != tc.want {
			t.Errorf("DestFor(%q, %q) = %q, want %q", tc.server, tc.name, got, tc.want)
		}
	}
	for _, tc := range []struct {
		server, name string
		want         bool
	}{
		{"", "", true},
		{"https://kubernetes.default.svc", "", true},
		{"https://kubernetes.default.svc/", "", true},
		{"", "in-cluster", true},
		{paymentsServer, "", false},
		{"", "payments-prod-use1", false},
	} {
		if got := IsLocal(tc.server, tc.name); got != tc.want {
			t.Errorf("IsLocal(%q, %q) = %v", tc.server, tc.name, got)
		}
	}

	byDest, ok := cfg.ClusterByName("payments-prod-use1")
	if !ok || byDest.Name != "argocd-t1" || byDest.Where() != "payments-prod-use1" {
		t.Fatalf("a destination's name finds its cluster: %+v", byDest)
	}
	if !byDest.Is("argocd-t1") || !byDest.Is("payments-prod-use1") || byDest.Is("search-prod-use2") {
		t.Fatal("Is matches the cluster and its destination only")
	}
}

func TestDestinationConfigProblems(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{"channel": "C", "clusters": [{"name": "a", "cluster": "x", "destinations": [{"name": "a"}]}]}`, `"a" is listed twice`},
		{`{"channel": "C", "clusters": [{"name": "a", "cluster": "x", "destinations": [{"name": "b"}]}, {"name": "c", "cluster": "y", "destinations": [{"name": "b"}]}]}`, `"b" is listed twice`},
		{`{"channel": "C", "clusters": [{"name": "a", "cluster": "x", "destinations": [{"server": "https://s"}]}]}`, "destinations[0] needs a name"},
		{`{"channel": "C", "clusters": [{"name": "a", "cluster": "x", "destinations": [{"name": "b", "role_arn": "arn:aws:iam::1:role/r"}]}]}`, "has a role_arn but no cluster"},
	} {
		if _, err := LoadConfig(tc.raw); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("want %q, got %v", tc.want, err)
		}
	}
}

// newHubHarness polls hubConfig: Applications live on the tools cluster, and
// each destination's pods on its own fake cluster.
func newHubHarness(t *testing.T, dests map[string]*fakeCluster) (*harness, *[]Cluster) {
	h := newHarness(t)
	h.app.Cfg = hubConfig(t)
	h.app.Cfg.WatchSeconds = 1
	h.cl = &fakeCluster{apps: map[string]json.RawMessage{}, objects: map[string]string{}}
	var mu sync.Mutex
	var connected []Cluster
	h.app.Connect = func(_ context.Context, cl Cluster) (ClusterAPI, error) {
		mu.Lock()
		defer mu.Unlock()
		connected = append(connected, cl)
		if c, ok := dests[cl.Cluster]; ok {
			return c, nil
		}
		return h.cl, nil
	}
	return h, &connected
}

func setDest(server string) func(map[string]any) {
	return func(m map[string]any) { obj(m, "spec", "destination")["server"] = server }
}

func TestPollReadsDestinationCluster(t *testing.T) {
	h, connected := newHubHarness(t, map[string]*fakeCluster{"payments-prod": apiCluster(t)})
	start := h.clock
	h.cl.set(t, fixture(t, "app-api-degraded.json"), func(m map[string]any) {
		setHealth("Degraded", start.Add(-time.Hour))(m)
		setDest(paymentsServer)(m)
	})

	h.poll(0)
	top := h.slack.topLevel()
	if len(top) != 1 || !strings.Contains(mustJSON(top[0]), "CrashLoopBackOff") {
		t.Fatalf("the baseline should explain api from pay's pods: %+v", top)
	}
	var pay bool
	for _, cl := range *connected {
		if cl.Cluster == "payments-prod" && cl.Region == "us-east-1" && cl.RoleARN == "arn:aws:iam::444455556666:role/reader" {
			pay = true
		}
	}
	if !pay {
		t.Fatalf("never connected to pay with its own region and role: %+v", *connected)
	}

	// web's deploy to pay names pay, and links with pay's vars and region.
	h.cl.set(t, fixture(t, "app-web-healthy.json"), setDest(paymentsServer))
	h.poll(time.Minute)
	top = h.slack.topLevel()
	if len(top) != 2 || top[1].Text != "web deployed to payments in use1-prod" {
		t.Fatalf("want web's deploy on payments-prod-use1, got %+v", top)
	}
	if b := mustJSON(top[1]); !strings.Contains(b, "cluster=payments") || !strings.Contains(b, "region=us-east-1") {
		t.Fatalf("links should use pay's vars and region: %s", b)
	}
}

func TestPollSkipsUnlistedDestination(t *testing.T) {
	h, _ := newHubHarness(t, nil)
	// the tools cluster has pods that would explain api, but api runs elsewhere
	h.cl.objects = apiCluster(t).objects
	start := h.clock
	h.cl.set(t, fixture(t, "app-api-degraded.json"), func(m map[string]any) {
		setHealth("Degraded", start.Add(-time.Hour))(m)
		setDest("https://unlisted.example.com")(m)
	})
	h.poll(0)
	top := h.slack.topLevel()
	if len(top) != 1 || strings.Contains(mustJSON(top[0]), "CrashLoopBackOff") {
		t.Fatalf("pods of an unlisted cluster must not be read from the Argo CD's: %+v", top)
	}
}

func TestMuteOnDestination(t *testing.T) {
	cfg := hubConfig(t)
	cl := cfg.Clusters[0]
	now := time.Now()

	m, err := ParseMuteArgs(cfg, []string{"api@payments-prod-use1", "1h"}, now)
	if err != nil || m.App != "api" || m.Cluster != "payments-prod-use1" {
		t.Fatalf("app@destination: %+v %v", m, err)
	}
	if !m.Matches(cl.ForDest("payments-prod-use1"), "api", KindIncidents, now) {
		t.Fatal("should cover api on pay")
	}
	if m.Matches(cl.ForDest("search-prod-use2"), "api", KindIncidents, now) || m.Matches(cl, "api", KindIncidents, now) {
		t.Fatal("should not cover api elsewhere")
	}

	if m, err = ParseMuteArgs(cfg, []string{"argocd-t1"}, now); err != nil || m.Cluster != "argocd-t1" || !m.Matches(cl.ForDest("payments-prod-use1"), "web", KindIncidents, now) {
		t.Fatalf("a mute on the cluster covers its destinations: %+v %v", m, err)
	}
	if m, err = ParseMuteArgs(cfg, []string{"prod"}, now); err != nil || m.Env != "prod" {
		t.Fatalf("destination environments can be muted: %+v %v", m, err)
	}
	if !m.Matches(cl.ForDest("search-prod-use2"), "web", KindIncidents, now) || m.Matches(cl.ForDest("tools"), "web", KindIncidents, now) {
		t.Fatal("an environment mute follows each destination's environment")
	}
	if _, err := ParseMuteArgs(cfg, []string{"api@nowhere"}, now); err == nil || !strings.Contains(err.Error(), "`payments-prod-use1`") {
		t.Fatalf("the error should list destinations: %v", err)
	}

	// Mute buttons carry the destination, so the form offers it.
	form := mustJSON(RenderMuteModal(cfg, MuteContext{Cluster: "payments-prod-use1", App: "api"}))
	for _, want := range []string{"app@api@payments-prod-use1", "cluster@payments-prod-use1", "env@prod", "api on payments in use1-prod", "All of payments in use1-prod"} {
		if !strings.Contains(form, want) {
			t.Errorf("mute form lacks %s: %s", want, form)
		}
	}
}
