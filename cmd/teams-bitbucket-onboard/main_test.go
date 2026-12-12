package main

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}
}

func TestTeamsRedaction(t *testing.T) {
	for _, code := range []int{0, 400, 200} {
		client := &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
			if code == 0 {
				return nil, errors.New("secret")
			}
			return response(code, "secret"), nil
		})}
		err := postTeams(client, "https://example.invalid/secret?sig=secret", "demo")
		if (err == nil) != (code == 200) || err != nil && strings.Contains(err.Error(), "secret") {
			t.Fatalf("unexpected result %v", err)
		}
	}
}

func TestMembership(t *testing.T) {
	for _, tc := range []struct {
		name, last  string
		add, failed bool
	}{
		{"existing", `{"isLastPage":true,"values":[{"name":"Alice"}]}`, false, false},
		{"missing", `{"isLastPage":true,"values":[]}`, true, false},
		{"bad page", `{}`, false, true},
		{"loop", `{"isLastPage":false,"values":[],"nextPageStart":9}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				requests++
				if r.Header.Get("Authorization") != "Bearer test" {
					t.Fatal("missing authorization")
				}
				if requests == 3 && tc.add && r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/add-users") {
					return response(204, ""), nil
				}
				q := r.URL.Query()
				if r.Method != "GET" || q.Get("context") != "a & b" || q.Get("filter") != "alice" || !strings.HasSuffix(r.URL.Path, "/more-members") {
					t.Fatal("unexpected request", r.URL)
				}
				if requests == 1 && q.Get("start") == "0" {
					return response(200, `{"isLastPage":false,"nextPageStart":9,"values":[{"name":"alice2"}]}`), nil
				}
				if requests != 2 || q.Get("start") != "9" {
					t.Fatal("bad page")
				}
				return response(200, tc.last), nil
			})}
			added, err := ensureMember(client, "https://example.invalid", "test", "a & b", "alice")
			if added != tc.add || (err != nil) != tc.failed || tc.add && requests != 3 {
				t.Fatalf("added=%v err=%v requests=%d", added, err, requests)
			}
		})
	}
}
