package argocdslack

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
)

const restHost = "abc123.execute-api.us-east-1.amazonaws.com"

func restEvent(method, resource, path string) events.APIGatewayProxyRequest {
	e := events.APIGatewayProxyRequest{Resource: resource, Path: path, HTTPMethod: method}
	e.RequestContext.DomainName = restHost
	e.RequestContext.Stage = "default"
	e.RequestContext.Path = "/default" + path
	e.RequestContext.Protocol = "HTTP/1.1"
	return e
}

func TestRestRequest(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString([]byte("token=x&text=mutes"))
	tests := []struct {
		name  string
		in    func(e *events.APIGatewayProxyRequest)
		check func(t *testing.T, r events.APIGatewayV2HTTPRequest)
	}{
		{
			name: "cookies move out of the headers",
			in: func(e *events.APIGatewayProxyRequest) {
				e.MultiValueHeaders = map[string][]string{"Cookie": {"a=1; b=2", "c=3"}, "X-Slack-Signature": {"v0=abc"}}
			},
			check: func(t *testing.T, r events.APIGatewayV2HTTPRequest) {
				if !reflect.DeepEqual(r.Cookies, []string{"a=1", "b=2", "c=3"}) {
					t.Fatalf("cookies: %q", r.Cookies)
				}
				if _, ok := r.Headers["cookie"]; ok || r.Headers["x-slack-signature"] != "v0=abc" {
					t.Fatalf("headers: %v", r.Headers)
				}
			},
		},
		{
			name: "multi-value headers are joined under lower-case keys",
			in: func(e *events.APIGatewayProxyRequest) {
				e.MultiValueHeaders = map[string][]string{"X-Forwarded-For": {"203.0.113.7", "198.51.100.1"}, "Content-Type": {"application/x-www-form-urlencoded"}}
			},
			check: func(t *testing.T, r events.APIGatewayV2HTTPRequest) {
				if r.Headers["x-forwarded-for"] != "203.0.113.7,198.51.100.1" || r.Headers["content-type"] != "application/x-www-form-urlencoded" {
					t.Fatalf("headers: %v", r.Headers)
				}
			},
		},
		{
			name: "single-value headers are used without multi-value ones",
			in: func(e *events.APIGatewayProxyRequest) {
				e.Headers = map[string]string{"User-Agent": "Slackbot 1.0", "Cookie": "a=1"}
			},
			check: func(t *testing.T, r events.APIGatewayV2HTTPRequest) {
				if r.Headers["user-agent"] != "Slackbot 1.0" || !reflect.DeepEqual(r.Cookies, []string{"a=1"}) {
					t.Fatalf("headers: %v, cookies: %q", r.Headers, r.Cookies)
				}
			},
		},
		{
			name: "multi-value query",
			in: func(e *events.APIGatewayProxyRequest) {
				e.QueryStringParameters = map[string]string{"done": "created", "tag": "b c"}
				e.MultiValueQueryStringParameters = map[string][]string{"done": {"created"}, "tag": {"a", "b c"}}
			},
			check: func(t *testing.T, r events.APIGatewayV2HTTPRequest) {
				if r.RawQueryString != "done=created&tag=a&tag=b+c" {
					t.Fatalf("raw query: %q", r.RawQueryString)
				}
				if !reflect.DeepEqual(r.QueryStringParameters, map[string]string{"done": "created", "tag": "a,b c"}) {
					t.Fatalf("query: %v", r.QueryStringParameters)
				}
			},
		},
		{
			name: "base64 request body",
			in: func(e *events.APIGatewayProxyRequest) {
				e.Body, e.IsBase64Encoded = b64, true
			},
			check: func(t *testing.T, r events.APIGatewayV2HTTPRequest) {
				if r.Body != b64 || !r.IsBase64Encoded {
					t.Fatalf("body: %q %v", r.Body, r.IsBase64Encoded)
				}
			},
		},
		{
			name: "source ip, user agent and request context",
			in: func(e *events.APIGatewayProxyRequest) {
				e.RequestContext.Identity.SourceIP = "203.0.113.7"
				e.RequestContext.Identity.UserAgent = "Slackbot 1.0"
				e.RequestContext.AccountID = "111122223333"
				e.RequestContext.APIID = "abc123"
				e.RequestContext.DomainPrefix = "abc123"
				e.RequestContext.RequestID = "req-1"
				e.RequestContext.RequestTime = "14/Nov/2026:14:00:00 +0000"
				e.RequestContext.RequestTimeEpoch = 1794664800000
				e.StageVariables = map[string]string{"k": "v"}
			},
			check: func(t *testing.T, r events.APIGatewayV2HTTPRequest) {
				rc := r.RequestContext
				want := events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: "POST", Path: "/slack/commands", Protocol: "HTTP/1.1", SourceIP: "203.0.113.7", UserAgent: "Slackbot 1.0"}
				if rc.HTTP != want {
					t.Fatalf("http: %+v", rc.HTTP)
				}
				if rc.AccountID != "111122223333" || rc.APIID != "abc123" || rc.DomainName != restHost || rc.DomainPrefix != "abc123" || rc.RequestID != "req-1" ||
					rc.Stage != "default" || rc.Time != "14/Nov/2026:14:00:00 +0000" || rc.TimeEpoch != 1794664800000 || r.StageVariables["k"] != "v" {
					t.Fatalf("context: %+v", rc)
				}
			},
		},
		{
			name: "path parameters and route key",
			in: func(e *events.APIGatewayProxyRequest) {
				e.Resource, e.Path, e.HTTPMethod = "/items/{id}", "/items/42", "GET"
				e.PathParameters = map[string]string{"id": "42"}
			},
			check: func(t *testing.T, r events.APIGatewayV2HTTPRequest) {
				if r.RouteKey != "GET /items/{id}" || r.RawPath != "/items/42" || r.PathParameters["id"] != "42" || r.Version != "2.0" {
					t.Fatalf("route: %q %q %v", r.RouteKey, r.RawPath, r.PathParameters)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := restEvent("POST", "/slack/commands", "/slack/commands")
			tt.in(&e)
			tt.check(t, restRequest(e))
		})
	}
}

func TestRestResponse(t *testing.T) {
	png := base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	tests := []struct {
		name string
		in   events.APIGatewayV2HTTPResponse
		want events.APIGatewayProxyResponse
	}{
		{
			name: "cookies become set-cookie headers",
			in:   events.APIGatewayV2HTTPResponse{StatusCode: 303, Headers: map[string]string{"Location": "https://example.com/setup"}, Cookies: []string{"a=1; Path=/", "b=2; Path=/"}},
			want: events.APIGatewayProxyResponse{StatusCode: 303, MultiValueHeaders: map[string][]string{"Location": {"https://example.com/setup"}, "Set-Cookie": {"a=1; Path=/", "b=2; Path=/"}}},
		},
		{
			name: "plain text passes through",
			in:   events.APIGatewayV2HTTPResponse{StatusCode: 200, Headers: map[string]string{"Content-Type": "text/plain"}, Body: "ok"},
			want: events.APIGatewayProxyResponse{StatusCode: 200, MultiValueHeaders: map[string][]string{"Content-Type": {"text/plain"}}, Body: "ok"},
		},
		{
			name: "base64 json goes back as text",
			in:   events.APIGatewayV2HTTPResponse{StatusCode: 200, Headers: map[string]string{"content-type": "application/json"}, Body: base64.StdEncoding.EncodeToString([]byte(`{"ok":true}`)), IsBase64Encoded: true},
			want: events.APIGatewayProxyResponse{StatusCode: 200, MultiValueHeaders: map[string][]string{"content-type": {"application/json"}}, Body: `{"ok":true}`},
		},
		{
			name: "base64 without a content type goes back as text",
			in:   events.APIGatewayV2HTTPResponse{StatusCode: 200, Body: base64.StdEncoding.EncodeToString([]byte("hi")), IsBase64Encoded: true},
			want: events.APIGatewayProxyResponse{StatusCode: 200, MultiValueHeaders: map[string][]string{}, Body: "hi"},
		},
		{
			name: "png stays base64",
			in:   events.APIGatewayV2HTTPResponse{StatusCode: 200, Headers: map[string]string{"Content-Type": "image/png"}, Body: png, IsBase64Encoded: true},
			want: events.APIGatewayProxyResponse{StatusCode: 200, MultiValueHeaders: map[string][]string{"Content-Type": {"image/png"}}, Body: png, IsBase64Encoded: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := restResponse(tt.in); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestTextContent(t *testing.T) {
	for ct, want := range map[string]bool{
		"": true, "text/html; charset=utf-8": true, "application/json": true, "application/problem+json": true,
		"application/xml": true, "application/javascript": true, "application/yaml": true,
		"application/x-www-form-urlencoded": true, "application/x-sh": true, "application/graphql": true,
		"image/png": false, "application/octet-stream": false, "application/zip": false,
	} {
		if got := textContent(ct); got != want {
			t.Errorf("%q: got %v", ct, got)
		}
	}
}

func handle(t *testing.T, app *App, event any) any {
	t.Helper()
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	out, err := app.Handle(context.Background(), raw, "test")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestHandleDispatchesByPayloadFormat(t *testing.T) {
	app, _, _ := setupApp(t)

	// a REST API sends payload format 1.0 and gets a 1.0 response
	rest, ok := handle(t, app, restEvent("GET", "/healthz", "/healthz")).(events.APIGatewayProxyResponse)
	if !ok || rest.StatusCode != http.StatusOK || rest.Body != "ok" {
		t.Fatalf("rest: %#v", rest)
	}

	// an HTTP API or function URL still takes the 2.0 path unchanged
	v2 := events.APIGatewayV2HTTPRequest{Version: "2.0", RawPath: "/healthz"}
	v2.RequestContext.HTTP.Method = "GET"
	v2.RequestContext.DomainName = restHost
	httpResp, ok := handle(t, app, v2).(events.APIGatewayV2HTTPResponse)
	if !ok || httpResp.StatusCode != http.StatusOK || httpResp.Body != "ok" {
		t.Fatalf("http api: %#v", httpResp)
	}

	// anything else is a job
	if _, err := app.Handle(context.Background(), json.RawMessage(`{"job":"nope"}`), "test"); err == nil || !strings.Contains(err.Error(), "unknown job") {
		t.Fatalf("job: %v", err)
	}
}

func TestRestSignedSlackCommand(t *testing.T) {
	app, sec, _ := setupApp(t)
	app.Now = func() time.Time { return t0 }
	ctx := context.Background()
	_ = sec.Put(ctx, SecretSigningSecret, "s3cret", true)

	body := "token=x&command=%2Fargocd&text=mutes&user_id=U1&channel_id=C1"
	ts := fmt.Sprint(t0.Unix())
	mac := hmac.New(sha256.New, []byte("s3cret"))
	fmt.Fprintf(mac, "v0:%s:%s", ts, body)

	// binary media types */* make a REST API send every body as base64
	e := restEvent("POST", "/slack/commands", "/slack/commands")
	e.MultiValueHeaders = map[string][]string{
		"Content-Type":              {"application/x-www-form-urlencoded"},
		"X-Slack-Request-Timestamp": {ts},
		"X-Slack-Signature":         {"v0=" + hex.EncodeToString(mac.Sum(nil))},
	}
	e.Body, e.IsBase64Encoded = base64.StdEncoding.EncodeToString([]byte(body)), true

	resp := handle(t, app, e).(events.APIGatewayProxyResponse)
	if resp.StatusCode != http.StatusOK || resp.IsBase64Encoded || !strings.Contains(resp.Body, "Nothing is muted.") {
		t.Fatalf("command: %#v", resp)
	}
	if !reflect.DeepEqual(resp.MultiValueHeaders["Content-Type"], []string{"application/json"}) {
		t.Fatalf("headers: %v", resp.MultiValueHeaders)
	}

	e.MultiValueHeaders["X-Slack-Signature"] = []string{"v0=00"}
	if resp := handle(t, app, e).(events.APIGatewayProxyResponse); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad signature: %d", resp.StatusCode)
	}
}

func TestRestSetupKeepsTheStageInURLs(t *testing.T) {
	app, sec, _ := setupApp(t)
	ctx := context.Background()

	page := handle(t, app, restEvent("GET", "/setup", "/setup")).(events.APIGatewayProxyResponse)
	if page.StatusCode != http.StatusOK || !strings.Contains(page.Body, "https://"+restHost+"/default/slack/interactivity") {
		t.Fatalf("page: %d", page.StatusCode)
	}
	var cookie string
	for _, c := range page.MultiValueHeaders["Set-Cookie"] {
		if strings.HasPrefix(c, csrfCookie+"=") {
			cookie = strings.SplitN(c, ";", 2)[0]
		}
	}
	if cookie == "" {
		t.Fatalf("no csrf cookie: %v", page.MultiValueHeaders)
	}

	form := url.Values{"csrf": {strings.TrimPrefix(cookie, csrfCookie+"=")}, "action": {"credentials"}, "client_id": {"111.222"},
		"client_secret": {strings.Repeat("c", 32)}, "signing_secret": {strings.Repeat("d", 32)}}
	e := restEvent("POST", "/setup", "/setup")
	e.MultiValueHeaders = map[string][]string{"Cookie": {"other=1; " + cookie}, "Content-Type": {"application/x-www-form-urlencoded"}}
	e.Body, e.IsBase64Encoded = base64.StdEncoding.EncodeToString([]byte(form.Encode())), true
	resp := handle(t, app, e).(events.APIGatewayProxyResponse)
	if resp.StatusCode != http.StatusSeeOther || !reflect.DeepEqual(resp.MultiValueHeaders["Location"], []string{"https://" + restHost + "/default/setup?done=credentials"}) {
		t.Fatalf("submit: %d %v", resp.StatusCode, resp.MultiValueHeaders)
	}
	if sec.Get(ctx, SecretClientSecret) != strings.Repeat("c", 32) {
		t.Fatal("credentials not saved")
	}
}

func TestBaseURL(t *testing.T) {
	app, _, _ := setupApp(t)
	for _, tt := range []struct{ domain, stage, want string }{
		{restHost, "default", "https://" + restHost + "/default"},
		{restHost, "$default", "https://" + restHost},
		{restHost, "", "https://" + restHost},
		{"slack.example.com", "default", "https://slack.example.com"},
	} {
		req := events.APIGatewayV2HTTPRequest{}
		req.RequestContext.DomainName, req.RequestContext.Stage = tt.domain, tt.stage
		if got := app.baseURL(req); got != tt.want {
			t.Errorf("%s %q: got %s", tt.domain, tt.stage, got)
		}
	}
	app.Cfg.Setup.BaseURL = "https://argocd-slack.example.com/"
	if got := app.baseURL(events.APIGatewayV2HTTPRequest{}); got != "https://argocd-slack.example.com" {
		t.Fatalf("configured: %s", got)
	}
}
