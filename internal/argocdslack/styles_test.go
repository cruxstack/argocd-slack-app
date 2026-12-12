package argocdslack

import (
	"strings"
	"testing"
)

func styleConfig(t *testing.T, compact bool) Config {
	t.Helper()
	c := "[]"
	if compact {
		c = `["preview-*", "*-canary"]`
	}
	cfg, err := LoadConfig(`{
		"channel": "C1", "compact_apps": ` + c + `,
		"clusters": [{"name": "t1", "cluster": "tools", "enabled": true, "deploy_icon": "https://icons.example/prod.png",
			"destinations": [
				{"name": "tools", "server": "https://kubernetes.default.svc"},
				{"name": "lab", "server": "https://lab.example", "deploy_icon": "https://icons.example/lab.png"}
			]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func containerIcon(p Payload) string {
	for _, b := range p.Blocks {
		if b["type"] == "container" {
			if icon, ok := b["icon"].(Block); ok {
				return icon["image_url"].(string)
			}
		}
	}
	return ""
}

func TestDeployIcon(t *testing.T) {
	cfg := styleConfig(t, false)
	cl := cfg.Clusters[0]
	render := func(place, app string, state DeployState) Payload {
		d := releaseDeploy()
		d.State = state
		return RenderDeploy(View{Cfg: cfg, Cluster: cl.ForDest(place), App: app, Namespace: "web", Rich: true, Now: at(30)}, d)
	}
	cases := []struct {
		place string
		state DeployState
		want  string
	}{
		{"", DeployHealthy, "https://icons.example/prod.png"},
		{"", DeployRolling, "https://icons.example/prod.png"},
		{"tools", DeployHealthy, "https://icons.example/prod.png"},
		{"lab", DeployHealthy, "https://icons.example/lab.png"},
		{"", DeployFailed, cfg.IconURL(iconFail)},
		{"", DeployStalled, cfg.IconURL(iconWarn)},
		{"", DeploySuperseded, cfg.IconURL(iconMuted)},
	}
	for _, c := range cases {
		p := render(c.place, "web", c.state)
		checkPayload(t, string(c.state), p)
		if got := containerIcon(p); got != c.want {
			t.Errorf("%s on %q: icon %q, want %q", c.state, c.place, got, c.want)
		}
	}
	// Previews get the full card unless compact_apps names them.
	if p := render("", "preview-pr-12", DeployHealthy); containerIcon(p) == "" {
		t.Errorf("preview without compact_previews: %s", mustJSON(p))
	}

	if _, err := LoadConfig(`{"channel": "C1", "clusters": [{"name": "t1", "cluster": "tools", "deploy_icon": "http://icons.example/a.png"}]}`); err == nil || !strings.Contains(err.Error(), "deploy_icon") {
		t.Errorf("want an https error, got %v", err)
	}
	if _, err := LoadConfig(`{"channel": "C1", "compact_apps": ["preview-["], "clusters": [{"name": "t1", "cluster": "tools"}]}`); err == nil || !strings.Contains(err.Error(), "compact_apps") {
		t.Errorf("want a pattern error, got %v", err)
	}
}

func TestCompactPreviews(t *testing.T) {
	cfg := styleConfig(t, true)
	cl := cfg.Clusters[0]
	render := func(app string, state DeployState) Payload {
		d := releaseDeploy()
		d.State = state
		return RenderDeploy(View{Cfg: cfg, Cluster: cl.ForDest("tools"), App: app, Namespace: "web", Rich: true, Now: at(30)}, d)
	}
	for _, state := range []DeployState{DeployRolling, DeployHealthy, DeploySuperseded} {
		p := render("preview-pr-12", state)
		if state == DeployHealthy {
			p = render("web-canary", state)
		}
		checkPayload(t, "compact "+string(state), p)
		if len(p.Blocks) != 1 || p.Blocks[0]["type"] != "context" {
			t.Fatalf("%s: want one context line, got %s", state, mustJSON(p))
		}
		if p.Metadata == nil || p.Metadata.EventType != "argocd_deploy" {
			t.Errorf("%s: compact lines keep their metadata", state)
		}
	}
	body := unescaped(render("preview-pr-12", DeployHealthy))
	for _, want := range []string{"https://icons.example/prod.png", "*preview-pr-12* v1.5.0 deployed to tools"} {
		if !strings.Contains(body, want) {
			t.Errorf("want %q in %s", want, body)
		}
	}

	// Trouble and other apps keep the card.
	for _, c := range []struct {
		app   string
		state DeployState
	}{{"preview-pr-12", DeployFailed}, {"preview-pr-12", DeployStalled}, {"web", DeployHealthy}} {
		if p := render(c.app, c.state); containerIcon(p) == "" {
			t.Errorf("%s %s: want the card, got %s", c.app, c.state, mustJSON(p))
		}
	}
}
