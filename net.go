package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// maxBody caps every answer: no response body is read past 2 MiB.
const maxBody int64 = 2 << 20

// newTransport is the default transport (proxies from the environment) with TLS 1.2 or later and small header caps.
func newTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	t.TLSHandshakeTimeout = 10 * time.Second
	t.MaxResponseHeaderBytes = 64 << 10
	return t
}

type answer struct {
	status int
	json   any // the decoded body (numbers as json.Number); nil when the body is not one JSON value
}

type redirectError struct{ status int }

func (e *redirectError) Error() string { return "redirect refused" }

// do sends one bounded request: https (or http on loopback) only, no redirects followed, a deadline for the whole
// exchange, and at most max bytes of body read.
func (a *app) do(method, rawURL string, body []byte, headers map[string]string, timeout time.Duration, max int64) (*answer, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.User != nil || !(u.Scheme == "https" || (u.Scheme == "http" && isLoopbackHost(u.Hostname()))) {
		return nil, newErr("invalid_url", "refusing to request %s", displayText(rawURL, 200))
	}
	host := displayText(u.Host, 100)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, rd)
	if err != nil {
		return nil, newErr("network_error", "could not build a request for %s", host)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{Transport: a.transport, CheckRedirect: func(next *http.Request, _ []*http.Request) error {
		status := 0
		if next.Response != nil {
			status = next.Response.StatusCode
		}
		return &redirectError{status: status}
	}}
	resp, err := client.Do(req)
	if err != nil {
		var re *redirectError
		if errors.As(err, &re) {
			return nil, newErr("redirect_refused", "%s answered with a redirect (HTTP %d); gh bills follows none", host, re.status)
		}
		if ctx.Err() != nil {
			return nil, newErr("timeout", "no answer from %s within %d s", host, int(timeout/time.Second))
		}
		return nil, newErr("network_error", "could not reach %s", host)
	}
	defer resp.Body.Close()
	if resp.ContentLength > max {
		return nil, newErr("response_too_large", "the answer from %s is over %d bytes", host, max)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, newErr("timeout", "no answer from %s within %d s", host, int(timeout/time.Second))
		}
		return nil, newErr("network_error", "the answer from %s could not be read", host)
	}
	if int64(len(data)) > max {
		return nil, newErr("response_too_large", "the answer from %s is over %d bytes", host, max)
	}
	return &answer{status: resp.StatusCode, json: decodeJSON(data)}, nil
}

// decodeJSON is exactly one JSON value (numbers kept as json.Number), else nil.
func decodeJSON(data []byte) any {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	return v
}

// githubGet reads the GitHub API; the token goes to the API base and nowhere else.
func (a *app) githubGet(path string, max int64) (*answer, error) {
	h := map[string]string{"Accept": "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28"}
	if tok := a.authToken(); tok != "" {
		h["Authorization"] = "Bearer " + tok
	}
	return a.do("GET", a.apiBase()+path, nil, h, a.timeout, max)
}

// originGet reads gitbills.com (or GITBILLS_ORIGIN): never with a credential.
func (a *app) originGet(path string, timeout time.Duration, max int64) (*answer, error) {
	return a.do("GET", a.originBase()+path, nil, nil, timeout, max)
}

// originGetAt reads a validated origin base: never with a credential.
func (a *app) originGetAt(origin, path string, timeout time.Duration, max int64) (*answer, error) {
	return a.do("GET", origin+path, nil, nil, timeout, max)
}

// originPostAt sends a JSON POST to a validated origin base: never with a credential.
func (a *app) originPostAt(origin, path string, payload any, timeout time.Duration, max int64) (*answer, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, newErr("internal", "could not encode JSON request body")
	}
	h := map[string]string{"Content-Type": "application/json"}
	return a.do("POST", origin+path, body, h, timeout, max)
}

func (a *app) apiHost() string    { return hostOf(a.apiBase()) }
func (a *app) originHost() string { return hostOf(a.originBase()) }

func hostOf(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return "?"
	}
	return u.Host
}

func httpFail(status int, host, what string) error {
	switch status {
	case 404:
		return newErr("not_found", "%s was not found on %s (or it is private)", what, host)
	case 403, 429:
		return newErr("rate_limited", "%s refused the request (HTTP %d): rate limited or forbidden; retry shortly", host, status)
	}
	return newErr("http_error", "%s answered HTTP %d for %s", host, status, what)
}

// Readers for decoded JSON: every field is checked for its kind before use.

func asObj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asArr(v any) []any {
	s, _ := v.([]any)
	return s
}

func asStr(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func strOr(v any) string {
	s, _ := v.(string)
	return s
}

// pick is the first of keys that is present and not null (JavaScript's a ?? b).
func pick(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return v
		}
	}
	return nil
}

const maxSafeInt = 1<<53 - 1

// safeInt is a whole JSON number within +-(2^53 - 1).
func safeInt(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	if i, err := strconv.ParseInt(string(n), 10, 64); err == nil {
		return i, i >= -maxSafeInt && i <= maxSafeInt
	}
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) || f != math.Trunc(f) || math.Abs(f) > maxSafeInt {
		return 0, false
	}
	return int64(f), true
}

// count is a whole number from 0; positive from 1.
func count(v any) (int64, bool) {
	n, ok := safeInt(v)
	return n, ok && n >= 0
}

func positive(v any) (int64, bool) {
	n, ok := safeInt(v)
	return n, ok && n > 0
}

func number(v any) (float64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, false
	}
	return f, true
}

// codeList is at most 8 snake_case codes from a list (anything else is dropped).
func codeList(v any) []string {
	out := []string{}
	for _, x := range asArr(v) {
		if s, ok := x.(string); ok && codeRE.MatchString(s) {
			out = append(out, s)
			if len(out) == 8 {
				break
			}
		}
	}
	return out
}

// shaOf is a 40-hex SHA, lowercased, or "".
func shaOf(v any) string {
	s, ok := v.(string)
	if !ok || !shaRE.MatchString(s) {
		return ""
	}
	return strings.ToLower(s)
}

// loginOf is a login (or bot account) from a string or a {login} object, or "".
func loginOf(v any) string {
	s, ok := v.(string)
	if !ok {
		s = strOr(asObj(v)["login"])
	}
	if !validAuthor(s) {
		return ""
	}
	return s
}

func ptr[T any](v T) *T { return &v }
