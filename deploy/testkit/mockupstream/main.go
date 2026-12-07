/*
Copyright (C) 2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/

package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

type object = map[string]any

var mockIdentityName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

type behavior struct {
	HeaderDelayMS      int    `json:"header_delay_ms"`
	FirstChunkDelayMS  int    `json:"first_chunk_delay_ms"`
	ChunkDelayMS       int    `json:"chunk_delay_ms"`
	StallAfter         int    `json:"stall_after"`
	Status             int    `json:"status"`
	StatusCount        int    `json:"status_count"`
	FailEvery          int    `json:"fail_every"`
	RedirectToIdentity string `json:"redirect_to_identity"`
	PromptTokens       int    `json:"prompt_tokens"`
	CompletionTokens   int    `json:"completion_tokens"`
	CachedPromptTokens int    `json:"cached_prompt_tokens"`
}

type identity struct {
	mu           sync.Mutex
	config       behavior
	counts       map[string]int64
	httpAttempts int64
}

type upstream struct {
	identities sync.Map
}

func (u *upstream) identity(name string) *identity {
	if saved, ok := u.identities.Load(name); ok {
		return saved.(*identity)
	}
	saved, _ := u.identities.LoadOrStore(name, &identity{
		config: behavior{PromptTokens: 10, CompletionTokens: 20},
		counts: make(map[string]int64),
	})
	return saved.(*identity)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (u *upstream) configure(w http.ResponseWriter, r *http.Request) {
	config := behavior{PromptTokens: 10, CompletionTokens: 20}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil ||
		config.HeaderDelayMS < 0 || config.HeaderDelayMS > 300000 ||
		config.FirstChunkDelayMS < 0 || config.FirstChunkDelayMS > 300000 ||
		config.ChunkDelayMS < 0 || config.ChunkDelayMS > 300000 ||
		config.StallAfter < 0 || config.StatusCount < 0 || config.FailEvery < 0 ||
		(config.FailEvery > 0 && (config.Status == 0 || config.StatusCount > 0)) ||
		(config.RedirectToIdentity != "" && (!mockIdentityName.MatchString(config.RedirectToIdentity) ||
			config.RedirectToIdentity == r.PathValue("name") || config.Status != 0)) ||
		config.PromptTokens < 0 || config.PromptTokens > 1000000 ||
		config.CachedPromptTokens < 0 || config.CachedPromptTokens > config.PromptTokens ||
		config.CompletionTokens < 0 || config.CompletionTokens > 1000000 ||
		(config.StatusCount > 0 && config.Status == 0) ||
		(config.Status != 0 && config.Status != 429 && config.Status != 500 && config.Status != 503) {
		http.Error(w, "invalid behavior", http.StatusBadRequest)
		return
	}
	s := u.identity(r.PathValue("name"))
	s.mu.Lock()
	s.config = config
	s.httpAttempts = 0
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, config)
}

func (u *upstream) stats(w http.ResponseWriter, r *http.Request) {
	s := u.identity(r.PathValue("name"))
	s.mu.Lock()
	if r.Method == http.MethodDelete {
		clear(s.counts)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var total int64
	counts := make(map[string]int64, len(s.counts))
	for path, count := range s.counts {
		counts[path] = count
		total += count
	}
	remaining := s.config.StatusCount
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, object{"total": total, "by_path": counts, "status_remaining": remaining})
}

func delay(ctx context.Context, ms int) bool {
	if ms == 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

type request struct {
	Model        string `json:"model"`
	Stream       bool   `json:"stream"`
	StreamFormat string `json:"stream_format"`
	N            int    `json:"n"`
}

const pixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jP1sAAAAASUVORK5CYII="

func (u *upstream) models(w http.ResponseWriter, r *http.Request) {
	models := []object{}
	for _, name := range []string{"t23-fixed", "t23-fixed@effort:high", "t23-ratio", "t23-expr"} {
		models = append(models, object{"id": name, "object": "model", "owned_by": "testkit"})
	}
	writeJSON(w, http.StatusOK, object{"object": "list", "data": models})
}

func (u *upstream) serve(w http.ResponseWriter, r *http.Request) {
	path := "/v1/" + r.PathValue("endpoint")
	s := u.identity(r.PathValue("name"))
	s.mu.Lock()
	s.counts[path]++
	s.httpAttempts++
	attempt := s.httpAttempts
	config := s.config
	if config.StatusCount > 0 {
		s.config.StatusCount--
	}
	s.mu.Unlock()

	if !delay(r.Context(), config.HeaderDelayMS) {
		return
	}
	if config.StatusCount > 0 || (config.FailEvery > 0 && attempt%int64(config.FailEvery) == 0) {
		writeJSON(w, config.Status, object{"error": object{"message": "configured mock error", "type": "mock_error", "code": config.Status}})
		return
	}
	if config.RedirectToIdentity != "" {
		http.Redirect(w, r, "/s/"+config.RedirectToIdentity+"/v1/models", http.StatusFound)
		return
	}
	if path == "/v1/models" {
		u.models(w, r)
		return
	}

	var req request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}

	total := config.PromptTokens + config.CompletionTokens
	usage := object{"prompt_tokens": config.PromptTokens, "completion_tokens": config.CompletionTokens, "total_tokens": total}
	if config.CachedPromptTokens > 0 {
		usage["prompt_tokens_details"] = object{"cached_tokens": config.CachedPromptTokens}
	}
	response := mockResponse(req.Model, "resp_mock", config)
	responseUsage := response["usage"]
	var frames []any
	var body object
	switch path {
	case "/v1/chat/completions":
		body = object{"id": "chatcmpl-mock", "object": "chat.completion", "created": time.Now().Unix(), "model": req.Model,
			"choices": []object{{"index": 0, "message": object{"role": "assistant", "content": "mock OK"}, "finish_reason": "stop"}}, "usage": usage}
		for _, content := range []string{"mock", " OK", ""} {
			frame := object{"id": "chatcmpl-mock", "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": req.Model}
			if content == "" {
				frame["choices"] = []object{{"index": 0, "delta": object{}, "finish_reason": "stop"}}
				frame["usage"] = usage
			} else {
				frame["choices"] = []object{{"index": 0, "delta": object{"role": "assistant", "content": content}, "finish_reason": nil}}
			}
			frames = append(frames, frame)
		}
	case "/v1/responses":
		body = response
		frames = []any{
			object{"type": "response.output_text.delta", "sequence_number": 0, "item_id": "msg_mock", "output_index": 0, "content_index": 0, "delta": "mock"},
			object{"type": "response.output_text.delta", "sequence_number": 1, "item_id": "msg_mock", "output_index": 0, "content_index": 0, "delta": " OK"},
			object{"type": "response.completed", "sequence_number": 2, "response": response},
		}
	case "/v1/images/generations":
		images := make([]object, 0, max(1, min(req.N, 10)))
		frames = append(frames, object{"type": "image_generation.partial_image", "partial_image_index": 0, "b64_json": pixel})
		for range cap(images) {
			images = append(images, object{"b64_json": pixel})
			frames = append(frames, object{"type": "image_generation.completed", "b64_json": pixel, "usage": responseUsage})
		}
		body = object{"created": time.Now().Unix(), "data": images, "usage": responseUsage}
	case "/v1/audio/speech":
		pcm := make([]byte, 4800)
		if req.StreamFormat != "sse" {
			// 100 ms of 24 kHz, 16-bit mono PCM wrapped in a WAV header.
			header := []byte("RIFF\x00\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\xc0\x5d\x00\x00\x80\xbb\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00")
			binary.LittleEndian.PutUint32(header[4:], uint32(len(pcm)+36))
			binary.LittleEndian.PutUint32(header[40:], uint32(len(pcm)))
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(append(header, pcm...))
			return
		}
		req.Stream = true
		encoded := base64.StdEncoding.EncodeToString(pcm)
		frames = []any{object{"type": "speech.audio.delta", "audio": encoded}, object{"type": "speech.audio.delta", "audio": encoded}, object{"type": "speech.audio.done", "usage": responseUsage}}
	}

	if !req.Stream {
		writeJSON(w, http.StatusOK, body)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	flusher := http.NewResponseController(w)
	if flusher.Flush() != nil || !delay(r.Context(), config.FirstChunkDelayMS) {
		return
	}
	for i, frame := range frames {
		if i != 0 && !delay(r.Context(), config.ChunkDelayMS) {
			return
		}
		data, err := json.Marshal(frame)
		if err != nil {
			return
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil || flusher.Flush() != nil {
			return
		}
		if i+1 == config.StallAfter {
			<-r.Context().Done()
			return
		}
	}
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	_ = flusher.Flush()
}

func mockResponse(model, id string, config behavior) object {
	message := object{"id": "msg_mock", "type": "message", "status": "completed", "role": "assistant",
		"content": []object{{"type": "output_text", "text": "mock OK", "annotations": []any{}}}}
	usage := object{"input_tokens": config.PromptTokens, "output_tokens": config.CompletionTokens,
		"total_tokens": config.PromptTokens + config.CompletionTokens}
	if config.CachedPromptTokens > 0 {
		usage["input_tokens_details"] = object{"cached_tokens": config.CachedPromptTokens}
	}
	return object{"id": id, "object": "response", "created_at": time.Now().Unix(), "status": "completed",
		"model": model, "output": []object{message}, "usage": usage}
}

func newHandler() http.Handler {
	u := new(upstream)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("PUT /_admin/s/{name}", u.configure)
	mux.HandleFunc("GET /_admin/s/{name}/stats", u.stats)
	mux.HandleFunc("DELETE /_admin/s/{name}/stats", u.stats)
	mux.HandleFunc("GET /s/{name}/v1/responses", u.responsesWS)
	for _, route := range []string{"POST chat/completions", "POST responses", "POST images/generations", "POST audio/speech", "GET models"} {
		method, endpoint, _ := strings.Cut(route, " ")
		mux.HandleFunc(method+" /s/{name}/v1/"+endpoint, func(w http.ResponseWriter, r *http.Request) {
			r.SetPathValue("endpoint", endpoint)
			u.serve(w, r)
		})
	}
	return mux
}

func main() {
	addr := os.Getenv("MOCK_LISTEN")
	if addr == "" {
		addr = "127.0.0.1:9000"
	}
	server := &http.Server{Addr: addr, Handler: newHandler(), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}
