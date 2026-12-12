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
		"clusters": [{"name": "t1", "cluster": "tools", "enabled": true, "deploy_emoji": ":ship:",
			"destinations": [
				{"name": "tools", "server": "https://kubernetes.default.svc"},
				{"name": "lab", "server": "https://lab.example", "deploy_emoji": "test_tube"}
			]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func containerOf(p Payload) Block {
	for _, b := range p.Blocks {
		if b["type"] == "container" {
			return b
		}
	}
	return nil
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

func TestDeployEmoji(t *testing.T) {
	cfg := styleConfig(t, false)
	cl := cfg.Clusters[0]
	render := func(place string, state DeployState, rich bool) Payload {
		d := releaseDeploy()
		d.State = state
		return RenderDeploy(View{Cfg: cfg, Cluster: cl.ForDest(place), App: "web", Namespace: "web", Rich: rich, Now: at(30)}, d)
	}
	cases := []struct {
		place string
		state DeployState
		emoji string
		icon  string
	}{
		{"", DeployHealthy, "ship", iconOK},
		{"tools", DeployRolling, "ship", iconRun},
		{"lab", DeployHealthy, "test_tube", iconOK},
		{"", DeployFailed, "ship", iconFail},
	}
	for _, c := range cases {
		p := render(c.place, c.state, true)
		checkPayload(t, string(c.state), p)
		if got := containerIcon(p); got != cfg.IconURL(c.icon) {
			t.Errorf("%s on %q: the status icon stays, got %q", c.state, c.place, got)
		}
		if !strings.HasSuffix(p.Text, "  :"+c.emoji+":") {
			t.Errorf("%s on %q: text %q should end in the emoji", c.state, c.place, p.Text)
		}
		title := containerOf(p)["rich_text_title"].(Block)["elements"].([]Block)[0]["elements"].([]Block)
		if last := title[len(title)-1]; last["type"] != "emoji" || last["name"] != c.emoji {
			t.Errorf("%s on %q: title should end in the emoji, got %v", c.state, c.place, last)
		}
		basic := render(c.place, c.state, false)
		if !strings.HasSuffix(basic.Blocks[0]["text"].(Block)["text"].(string), ":"+c.emoji+":") {
			t.Errorf("%s on %q: basic heading should end in the emoji: %s", c.state, c.place, mustJSON(basic.Blocks[0]))
		}
	}

	plain, _ := LoadConfig(`{"channel": "C1", "clusters": [{"name": "dev", "cluster": "dev", "enabled": true}]}`)
	p := RenderDeploy(View{Cfg: plain, Cluster: plain.Clusters[0], App: "web", Rich: true, Now: at(30)}, releaseDeploy())
	if strings.Contains(p.Text, ":") {
		t.Errorf("no emoji unless set: %q", p.Text)
	}

	if _, err := LoadConfig(`{"channel": "C1", "clusters": [{"name": "t1", "cluster": "tools", "deploy_emoji": "<!here>"}]}`); err == nil || !strings.Contains(err.Error(), "deploy_emoji") {
		t.Errorf("want an emoji name error, got %v", err)
	}
}

func TestCompactApps(t *testing.T) {
	cfg := styleConfig(t, true)
	cl := cfg.Clusters[0]
	render := func(app string, state DeployState) Payload {
		d := releaseDeploy()
		d.State = state
		return RenderDeploy(View{Cfg: cfg, Cluster: cl.ForDest("tools"), App: app, Namespace: "web", Rich: true, Now: at(30)}, d)
	}
	for _, c := range []struct {
		app   string
		state DeployState
	}{{"preview-pr-12", DeployRolling}, {"web-canary", DeployHealthy}, {"preview-pr-12", DeploySuperseded}} {
		p := render(c.app, c.state)
		checkPayload(t, "compact "+string(c.state), p)
		if len(p.Blocks) != 1 || p.Blocks[0]["type"] != "context" {
			t.Fatalf("%s %s: want one context line, got %s", c.app, c.state, mustJSON(p))
		}
		if p.Metadata == nil || p.Metadata.EventType != "argocd_deploy" {
			t.Errorf("%s: compact lines keep their metadata", c.state)
		}
	}
	body := unescaped(render("preview-pr-12", DeployHealthy))
	for _, want := range []string{cfg.IconURL(iconOK), "*preview-pr-12* v1.5.0 deployed to tools  :ship:"} {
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

	off := styleConfig(t, false)
	d := releaseDeploy()
	if p := RenderDeploy(View{Cfg: off, Cluster: off.Clusters[0], App: "preview-pr-12", Rich: true, Now: at(30)}, d); containerIcon(p) == "" {
		t.Errorf("previews get the card unless compact_apps names them: %s", mustJSON(p))
	}
	if _, err := LoadConfig(`{"channel": "C1", "compact_apps": ["preview-["], "clusters": [{"name": "t1", "cluster": "tools"}]}`); err == nil || !strings.Contains(err.Error(), "compact_apps") {
		t.Errorf("want a pattern error, got %v", err)
	}
}
