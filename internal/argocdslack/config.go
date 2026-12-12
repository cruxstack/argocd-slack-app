package argocdslack

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

// Config is ARGOCD_SLACK_CONFIG.
type Config struct {
	DryRun          bool              `json:"dry_run"`
	Channel         string            `json:"channel"`
	ChannelOverride string            `json:"channel_override"`
	Timezone        string            `json:"timezone"`
	WatchSeconds    int               `json:"watch_seconds"`
	RichBlocks      *bool             `json:"rich_blocks"`
	PreviewPrefix   string            `json:"preview_prefix"`
	CompactApps     []string          `json:"compact_apps"`
	Grace           Grace             `json:"grace"`
	Owners          map[string]string `json:"owners"`
	Annotations     Annotations       `json:"annotations"`
	SCM             SCM               `json:"scm"`
	Links           []Link            `json:"links"`
	Clusters        []Cluster         `json:"clusters"`
	Setup           SetupConfig       `json:"setup"`
	IconBaseURL     string            `json:"icon_base_url"`

	loc *time.Location
}

// SetupConfig controls the web installer that creates and installs the Slack
// app. Turn it on for the first deploy and off once the app is installed.
type SetupConfig struct {
	Enabled bool   `json:"enabled"`
	AppName string `json:"app_name"`
	BaseURL string `json:"base_url"`
	Command string `json:"command"`
}

// Grace holds every timing rule.
type Grace struct {
	Incident       Duration `json:"incident"`
	Autoscaler     Duration `json:"autoscaler"`
	Flap           Duration `json:"flap"`
	DeployWindow   Duration `json:"deploy_window"`
	Stall          Duration `json:"stall"`
	LongRunning    Duration `json:"long_running"`
	PreviewCleanup Duration `json:"preview_cleanup"`
	AnnotationLag  Duration `json:"annotation_lag"`
}

// Annotations names the Application annotations that carry deploy metadata.
// Empty names fall back to what Argo CD records itself.
type Annotations struct {
	Repo       string `json:"repo"`
	Commit     string `json:"commit"`
	Version    string `json:"version"`
	Actor      string `json:"actor"`
	ApprovedBy string `json:"approved_by"`
	PR         string `json:"pr"`
	Title      string `json:"title"`
	RunURL     string `json:"run_url"`
	Changes    string `json:"changes"`
}

// SCM builds links from {repo}, {commit}, {pr}, {version}, {from} and {to}.
type SCM struct {
	CommitURL  string `json:"commit_url"`
	PRURL      string `json:"pr_url"`
	VersionURL string `json:"version_url"`
	CompareURL string `json:"compare_url"`
}

// Link is a button on every message; URL is a template.
type Link struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

// Cluster is one Argo CD instance the app watches.
type Cluster struct {
	Name         string            `json:"name"`
	Label        string            `json:"label"`
	Env          string            `json:"env"`
	Region       string            `json:"region"`
	Cluster      string            `json:"cluster"`
	RoleARN      string            `json:"role_arn"`
	Namespace    string            `json:"namespace"`
	ArgoCDURL    string            `json:"argocd_url"`
	Channel      string            `json:"channel"`
	Enabled      bool              `json:"enabled"`
	LogLines     bool              `json:"log_lines"`
	Links        []Link            `json:"links"`
	Vars         map[string]string `json:"vars"`
	Destinations []Destination     `json:"destinations"`
	DeployEmoji  string            `json:"deploy_emoji"`

	dest string // the destination an app runs on, set by ForDest
}

// Destination is a cluster the Argo CD deploys to besides its own. Apps sent
// there are shown under its label or name, and their pods are read from it.
type Destination struct {
	Name        string            `json:"name"`
	Label       string            `json:"label"`
	Server      string            `json:"server"`
	Cluster     string            `json:"cluster"`
	Region      string            `json:"region"`
	RoleARN     string            `json:"role_arn"`
	Env         string            `json:"env"`
	LogLines    *bool             `json:"log_lines"`
	Vars        map[string]string `json:"vars"`
	DeployEmoji string            `json:"deploy_emoji"`
}

// Duration reads "5m" style JSON strings, plus d (days) and w (weeks).
type Duration struct{ time.Duration }

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := parseDuration(s)
	if err != nil {
		return err
	}
	d.Duration = v
	return nil
}

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

func parseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if n := len(s); n > 1 && (s[n-1] == 'd' || s[n-1] == 'w') {
		var v int
		if _, err := fmt.Sscanf(s[:n-1], "%d", &v); err != nil {
			return 0, fmt.Errorf("bad duration %q", s)
		}
		unit := 24 * time.Hour
		if s[n-1] == 'w' {
			unit *= 7
		}
		return time.Duration(v) * unit, nil
	}
	return time.ParseDuration(s)
}

// LoadConfig parses the config, fills defaults and reports every problem.
func LoadConfig(raw string) (Config, error) {
	var c Config
	if strings.TrimSpace(raw) == "" {
		return c, errors.New("ARGOCD_SLACK_CONFIG is empty")
	}
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return c, fmt.Errorf("failed to parse ARGOCD_SLACK_CONFIG: %w", err)
	}
	def := func(d *Duration, v time.Duration) {
		if d.Duration == 0 {
			d.Duration = v
		}
	}
	def(&c.Grace.Incident, 5*time.Minute)
	def(&c.Grace.Autoscaler, 10*time.Minute)
	def(&c.Grace.Flap, 15*time.Minute)
	def(&c.Grace.DeployWindow, 10*time.Minute)
	def(&c.Grace.Stall, 15*time.Minute)
	def(&c.Grace.LongRunning, 24*time.Hour)
	def(&c.Grace.PreviewCleanup, 72*time.Hour)
	def(&c.Grace.AnnotationLag, 5*time.Minute)
	if c.WatchSeconds <= 0 || c.WatchSeconds > 58 {
		c.WatchSeconds = 55
	}
	if c.Timezone == "" {
		c.Timezone = "UTC"
	}
	if c.PreviewPrefix == "" {
		c.PreviewPrefix = "preview-"
	}
	if c.SCM.CommitURL == "" {
		c.SCM.CommitURL = "https://github.com/{repo}/commit/{commit}"
	}
	if c.SCM.PRURL == "" {
		c.SCM.PRURL = "https://github.com/{repo}/pull/{pr}"
	}
	if c.SCM.CompareURL == "" {
		c.SCM.CompareURL = "https://github.com/{repo}/compare/{from}...{to}"
	}
	if c.Setup.AppName == "" {
		c.Setup.AppName = "Argo CD"
	}
	if c.Setup.Command == "" {
		c.Setup.Command = "/argocd"
	}
	if c.IconBaseURL == "" {
		c.IconBaseURL = DefaultIconBaseURL("main")
	}

	var problems []string
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		problems = append(problems, fmt.Sprintf("timezone %q: %v", c.Timezone, err))
	}
	c.loc = loc
	// clusters and destinations share one namespace: mutes name either
	seen := map[string]bool{}
	named := func(name, what string) {
		switch {
		case name == "":
			problems = append(problems, what+" needs a name")
		case seen[name]:
			problems = append(problems, fmt.Sprintf("%q is listed twice among clusters and destinations", name))
		case name == DemoCluster:
			problems = append(problems, fmt.Sprintf("name %q is kept for `/argocd demo`", DemoCluster))
		}
		seen[name] = true
	}
	for _, pat := range c.CompactApps {
		if _, err := path.Match(pat, ""); err != nil {
			problems = append(problems, fmt.Sprintf("compact_apps: bad pattern %q", pat))
		}
	}
	emoji := func(name string, e *string) {
		*e = strings.Trim(*e, ":")
		if *e != "" && !emojiName.MatchString(*e) {
			problems = append(problems, fmt.Sprintf("%q: deploy_emoji must be an emoji name, such as ship", name))
		}
	}
	for i := range c.Clusters {
		cl := &c.Clusters[i]
		named(cl.Name, fmt.Sprintf("clusters[%d]", i))
		if cl.Cluster == "" {
			problems = append(problems, fmt.Sprintf("cluster %q needs the EKS cluster name in `cluster`", cl.Name))
		}
		if cl.Enabled && c.ChannelFor(*cl) == "" {
			problems = append(problems, fmt.Sprintf("cluster %q has no channel and there is no default channel", cl.Name))
		}
		if cl.Namespace == "" {
			cl.Namespace = "argocd"
		}
		if cl.Region == "" {
			cl.Region = "us-east-1"
		}
		emoji(cl.Name, &cl.DeployEmoji)
		for j := range cl.Destinations {
			d := &cl.Destinations[j]
			named(d.Name, fmt.Sprintf("cluster %q destinations[%d]", cl.Name, j))
			emoji(d.Name, &d.DeployEmoji)
			if d.Region == "" {
				d.Region = cl.Region
			}
			if d.Cluster == "" && d.RoleARN != "" {
				problems = append(problems, fmt.Sprintf("destination %q has a role_arn but no cluster", d.Name))
			}
		}
	}
	if !strings.HasPrefix(c.Setup.Command, "/") || strings.ContainsAny(c.Setup.Command, " \t") {
		problems = append(problems, "setup.command must look like /argocd")
	}
	for _, l := range c.Links {
		if l.Text == "" || l.URL == "" {
			problems = append(problems, "every link needs text and url")
		}
	}
	if len(problems) > 0 {
		return c, errors.New("invalid ARGOCD_SLACK_CONFIG: " + strings.Join(problems, "; "))
	}
	return c, nil
}

// DefaultIconBaseURL serves the status icons from this repository at ref.
func DefaultIconBaseURL(ref string) string {
	return "https://raw.githubusercontent.com/cruxstack/argocd-slack-app/" + ref + "/assets/status"
}

// IconURL is the address of a status icon, or "" when icons are off.
func (c Config) IconURL(name string) string {
	if c.IconBaseURL == "" || c.IconBaseURL == "none" {
		return ""
	}
	return strings.TrimRight(c.IconBaseURL, "/") + "/" + name + ".png"
}

// Rich reports whether the newer Block Kit blocks are enabled.
func (c Config) Rich() bool { return c.RichBlocks == nil || *c.RichBlocks }

// Location is the zone used for the digest and its date.
func (c Config) Location() *time.Location {
	if c.loc == nil {
		return time.UTC
	}
	return c.loc
}

// ClusterByName finds a configured cluster, or a destination as its cluster
// shown under the destination's name.
func (c Config) ClusterByName(name string) (Cluster, bool) {
	for _, cl := range c.Clusters {
		if cl.Name == name {
			return cl, true
		}
	}
	for _, cl := range c.Clusters {
		for _, d := range cl.Destinations {
			if d.Name == name {
				return cl.ForDest(name), true
			}
		}
	}
	return Cluster{}, false
}

// Places are the cluster itself, then each destination as ForDest gives it.
func (cl Cluster) Places() []Cluster {
	out := []Cluster{cl}
	for _, d := range cl.Destinations {
		out = append(out, cl.ForDest(d.Name))
	}
	return out
}

// Where names the cluster an app runs on: its destination, else the cluster.
func (cl Cluster) Where() string {
	if cl.dest != "" {
		return cl.dest
	}
	return cl.Name
}

// Shown is how messages name the cluster an app runs on: Where, or its label.
func (cl Cluster) Shown() string { return orDefault(cl.Label, cl.Where()) }

// Is reports whether name is the cluster or the destination it stands for.
func (cl Cluster) Is(name string) bool { return name == cl.Name || name == cl.Where() }

// ForDest is the cluster as seen from one of its destinations: shown under
// the destination's name and label, with its environment, region, vars and log setting,
// and connected to its EKS cluster when it has one. Name stays the cluster's,
// since records and Slack actions are keyed by it. Unknown names return the
// cluster unchanged.
func (cl Cluster) ForDest(name string) Cluster {
	for _, d := range cl.Destinations {
		if d.Name != name {
			continue
		}
		out := cl
		out.dest, out.Label = d.Name, d.Label
		if d.Env != "" {
			out.Env = d.Env
		}
		if d.Cluster != "" {
			out.Cluster, out.Region, out.RoleARN = d.Cluster, d.Region, d.RoleARN
		}
		if d.LogLines != nil {
			out.LogLines = *d.LogLines
		}
		if d.DeployEmoji != "" {
			out.DeployEmoji = d.DeployEmoji
		}
		if len(d.Vars) > 0 {
			out.Vars = map[string]string{}
			for k, v := range cl.Vars {
				out.Vars[k] = v
			}
			for k, v := range d.Vars {
				out.Vars[k] = v
			}
		}
		return out
	}
	return cl
}

// inCluster is Argo CD's name and address for the cluster it runs in.
const (
	inClusterName   = "in-cluster"
	inClusterServer = "https://kubernetes.default.svc"
)

// DestFor names the destination an Application's destination matches, by
// server or by Argo CD cluster name, or "" when none does.
func (cl Cluster) DestFor(server, name string) string {
	server = strings.TrimRight(server, "/")
	for _, d := range cl.Destinations {
		if (server != "" && strings.TrimRight(d.Server, "/") == server) || (name != "" && d.Name == name) {
			return d.Name
		}
	}
	return ""
}

// IsLocal reports whether an Application deploys to the cluster Argo CD runs in.
func IsLocal(server, name string) bool {
	server = strings.TrimRight(server, "/")
	return (server == "" && name == "") || server == inClusterServer || name == inClusterName
}

// ChannelFor is where a cluster posts; the override sends everything to one
// channel, for example while testing.
func (c Config) ChannelFor(cl Cluster) string {
	switch {
	case c.ChannelOverride != "":
		return c.ChannelOverride
	case cl.Channel != "":
		return cl.Channel
	}
	return c.Channel
}

// IsPreview marks preview environments.
func (c Config) IsPreview(app string) bool {
	return c.PreviewPrefix != "" && strings.HasPrefix(app, c.PreviewPrefix)
}

// IsCompact reports whether the app's deploys post as one line while they go well.
func (c Config) IsCompact(app string) bool {
	for _, pat := range c.CompactApps {
		if ok, _ := path.Match(pat, app); ok {
			return true
		}
	}
	return false
}

// AppURL links the app in this cluster's Argo CD.
func (cl Cluster) AppURL(app string) string {
	if cl.ArgoCDURL == "" {
		return ""
	}
	return strings.TrimRight(cl.ArgoCDURL, "/") + "/applications/" + url.PathEscape(cl.Namespace) + "/" + url.PathEscape(app)
}

var placeholder = regexp.MustCompile(`\{([a-z0-9_]+)\}`)

var emojiName = regexp.MustCompile(`^[a-z0-9_+'-]+$`)

// expand fills {name} placeholders from vars, URL-escaping each value and
// leaving unknown names as they are.
func expand(tmpl string, vars map[string]string) string {
	return placeholder.ReplaceAllStringFunc(tmpl, func(m string) string {
		if v, ok := vars[m[1:len(m)-1]]; ok {
			return url.QueryEscape(v)
		}
		return m
	})
}

// ResolvedLinks are the link buttons for one app: the cluster's links first,
// then the global ones, three at most.
func (c Config) ResolvedLinks(cl Cluster, app, namespace string) []Link {
	vars := map[string]string{}
	for k, v := range cl.Vars {
		vars[k] = v
	}
	for k, v := range map[string]string{"app": app, "namespace": namespace, "cluster": cl.Name, "env": cl.Env, "region": cl.Region} {
		vars[k] = v
	}
	var out []Link
	for _, l := range append(append([]Link{}, cl.Links...), c.Links...) {
		if len(out) == 3 {
			break
		}
		out = append(out, Link{Text: l.Text, URL: expand(l.URL, vars)})
	}
	return out
}

// CommitURL links a commit, or "" without a repo and commit.
func (c Config) CommitURL(repo, commit string) string {
	if repo == "" || commit == "" {
		return ""
	}
	return expandRaw(c.SCM.CommitURL, map[string]string{"repo": repo, "commit": commit})
}

// PRURL links a pull request, or "" without a repo and number.
func (c Config) PRURL(repo, pr string) string {
	if repo == "" || pr == "" {
		return ""
	}
	return expandRaw(c.SCM.PRURL, map[string]string{"repo": repo, "pr": pr})
}

// VersionURL links a version, or "" without a repo, version and template.
func (c Config) VersionURL(repo, version string) string {
	if repo == "" || version == "" || c.SCM.VersionURL == "" {
		return ""
	}
	return expandRaw(c.SCM.VersionURL, map[string]string{"repo": repo, "version": version})
}

// CompareURL links the changes between two versions or commits.
func (c Config) CompareURL(repo, from, to string) string {
	if repo == "" || from == "" || to == "" || c.SCM.CompareURL == "" {
		return ""
	}
	return expandRaw(c.SCM.CompareURL, map[string]string{"repo": repo, "from": from, "to": to})
}

// expandRaw fills placeholders without escaping, so repo names keep their slash.
func expandRaw(tmpl string, vars map[string]string) string {
	return placeholder.ReplaceAllStringFunc(tmpl, func(m string) string {
		if v, ok := vars[m[1:len(m)-1]]; ok {
			return v
		}
		return m
	})
}
