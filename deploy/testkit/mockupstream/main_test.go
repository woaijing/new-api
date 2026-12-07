/*
Copyright (C) 2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMockHTTPBehavior(t *testing.T) {
	handler := newHandler()
	call := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
		}
		return rec
	}
	count := func(name string, want int64) {
		t.Helper()
		rec := call(http.MethodGet, "/_admin/s/"+name+"/stats", "", 200)
		var result struct {
			Total  int64            `json:"total"`
			ByPath map[string]int64 `json:"by_path"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Total != want || result.ByPath["/v1/models"] != want {
			t.Errorf("%s: got %+v, want %d requests to /v1/models", name, result, want)
		}
	}

	call(http.MethodPut, "/_admin/s/source", `{"redirect_to_identity":"target"}`, 200)
	for _, invalid := range []string{
		`{"redirect_to_identity":"source"}`, `{"redirect_to_identity":"//elsewhere.invalid"}`,
		`{"fail_every":2}`, `{"fail_every":2,"status":503,"status_count":1}`,
	} {
		call(http.MethodPut, "/_admin/s/source", invalid, 400)
	}
	redirect := call(http.MethodGet, "/s/source/v1/models", "", 302)
	location := redirect.Header().Get("Location")
	if location != "/s/target/v1/models" {
		t.Fatalf("unexpected redirect location %q", location)
	}
	count("source", 1)
	count("target", 0)
	call(http.MethodGet, location, "", 200)
	count("target", 1)

	call(http.MethodPut, "/_admin/s/target", `{"status":503,"fail_every":2}`, 200)
	call(http.MethodGet, location, "", 200)
	call(http.MethodDelete, "/_admin/s/target/stats", "", 204)
	count("target", 0)
	call(http.MethodGet, location, "", 503)
	call(http.MethodGet, location, "", 200)
	call(http.MethodGet, location, "", 503)
	count("target", 3)
	count("source", 1)
	call(http.MethodPut, "/_admin/s/target", `{}`, 200)
	call(http.MethodGet, location, "", 200)
	count("target", 4)
	call(http.MethodPut, "/_admin/s/source", `{"prompt_tokens":10,"cached_prompt_tokens":11}`, 400)
	call(http.MethodPut, "/_admin/s/source", `{"prompt_tokens":10,"cached_prompt_tokens":4}`, 200)
	for _, test := range []struct{ endpoint, request, want string }{
		{"chat/completions", `{"model":"fixture"}`, `"prompt_tokens_details":{"cached_tokens":4}`},
		{"responses", `{"model":"fixture"}`, `"input_tokens_details":{"cached_tokens":4}`},
	} {
		rec := call(http.MethodPost, "/s/source/v1/"+test.endpoint, test.request, 200)
		if !strings.Contains(rec.Body.String(), test.want) {
			t.Errorf("missing cache usage in %s: %s", test.endpoint, rec.Body.String())
		}
	}
}
