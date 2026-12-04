package argocdslack

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/aws/aws-lambda-go/events"
)

// restRaw serves a request from an API Gateway REST API, whose Lambda proxy
// integration always sends payload format 1.0, through the HTTP API handlers.
func (a *App) restRaw(ctx context.Context, raw json.RawMessage) events.APIGatewayProxyResponse {
	var req events.APIGatewayProxyRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		a.Log.WarnContext(ctx, "failed to decode api gateway request", "error", err)
		return restResponse(respond(http.StatusBadRequest, "bad request"))
	}
	return restResponse(a.HTTP(ctx, restRequest(req), a.now()))
}

// restRequest converts a REST API request (payload format 1.0) into the HTTP
// API request (2.0) the handlers take.
func restRequest(e events.APIGatewayProxyRequest) events.APIGatewayV2HTTPRequest {
	query := e.MultiValueQueryStringParameters
	if query == nil && e.QueryStringParameters != nil {
		query = map[string][]string{}
		for k, v := range e.QueryStringParameters {
			query[k] = []string{v}
		}
	}
	var params map[string]string
	if len(query) > 0 {
		params = make(map[string]string, len(query))
		for k, v := range query {
			params[k] = strings.Join(v, ",")
		}
	}

	multi := e.MultiValueHeaders
	if multi == nil {
		multi = map[string][]string{}
		for k, v := range e.Headers {
			multi[k] = []string{v}
		}
	}
	grouped := map[string][]string{}
	for _, k := range slices.Sorted(maps.Keys(multi)) {
		lk := strings.ToLower(k)
		grouped[lk] = append(grouped[lk], multi[k]...)
	}
	headers := make(map[string]string, len(grouped))
	var cookies []string
	for k, vs := range grouped {
		if k != "cookie" {
			headers[k] = strings.Join(vs, ",")
			continue
		}
		// HTTP APIs hand cookies over in their own field, not as a header
		for _, v := range vs {
			for c := range strings.SplitSeq(v, ";") {
				if c = strings.TrimSpace(c); c != "" {
					cookies = append(cookies, c)
				}
			}
		}
	}

	rc := e.RequestContext
	routeKey := e.HTTPMethod + " " + e.Resource
	return events.APIGatewayV2HTTPRequest{
		Version:               "2.0",
		RouteKey:              routeKey,
		RawPath:               e.Path,
		RawQueryString:        url.Values(query).Encode(),
		Cookies:               cookies,
		Headers:               headers,
		QueryStringParameters: params,
		PathParameters:        e.PathParameters,
		StageVariables:        e.StageVariables,
		Body:                  e.Body,
		IsBase64Encoded:       e.IsBase64Encoded,
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			RouteKey:     routeKey,
			AccountID:    rc.AccountID,
			APIID:        rc.APIID,
			DomainName:   rc.DomainName,
			DomainPrefix: rc.DomainPrefix,
			RequestID:    rc.RequestID,
			Stage:        rc.Stage,
			Time:         rc.RequestTime,
			TimeEpoch:    rc.RequestTimeEpoch,
			HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{
				Method:    e.HTTPMethod,
				Path:      e.Path,
				Protocol:  rc.Protocol,
				SourceIP:  rc.Identity.SourceIP,
				UserAgent: rc.Identity.UserAgent,
			},
		},
	}
}

// restResponse converts a handler's HTTP API response into a REST API proxy
// response.
func restResponse(r events.APIGatewayV2HTTPResponse) events.APIGatewayProxyResponse {
	headers := make(map[string][]string, len(r.Headers)+1)
	contentType := ""
	for k, v := range r.Headers {
		headers[k] = []string{v}
		if strings.EqualFold(k, "Content-Type") {
			contentType = v
		}
	}
	if len(r.Cookies) > 0 {
		headers["Set-Cookie"] = append(headers["Set-Cookie"], r.Cookies...)
	}
	body, b64 := r.Body, r.IsBase64Encoded
	// a REST API turns base64 back into bytes only when the request's Accept
	// header matches its binary media types, so text goes back as text
	if b64 && textContent(contentType) {
		if b, err := base64.StdEncoding.DecodeString(body); err == nil {
			body, b64 = string(b), false
		}
	}
	return events.APIGatewayProxyResponse{StatusCode: r.StatusCode, MultiValueHeaders: headers, Body: body, IsBase64Encoded: b64}
}

func textContent(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if ct == "" || strings.HasPrefix(ct, "text/") {
		return true
	}
	for _, s := range []string{"json", "xml", "javascript", "yaml", "x-www-form-urlencoded", "x-sh", "graphql"} {
		if strings.Contains(ct, s) {
			return true
		}
	}
	return false
}
