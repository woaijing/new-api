/*
Copyright (C) 2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/

package main

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// This fixture implements the small Responses subset needed for the checklist.
// It accepts complete, masked client frames up to 64 KiB and answers ping/close.
func (u *upstream) responsesWS(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Sec-WebSocket-Key")
	decoded, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(decoded) != 16 || r.Header.Get("Sec-WebSocket-Version") != "13" ||
		!strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "WebSocket upgrade required", http.StatusBadRequest)
		return
	}
	conn, stream, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	accept := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	_, _ = fmt.Fprintf(stream, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(accept[:]))
	if stream.Flush() != nil {
		return
	}

	s := u.identity(r.PathValue("name"))
	for turn := 1; ; turn++ {
		_ = conn.SetDeadline(time.Now().Add(5 * time.Minute))
		op, payload, err := readFrame(stream)
		if err != nil {
			return
		}
		switch op {
		case 8:
			_ = writeFrame(stream, 8, payload)
			return
		case 9:
			if writeFrame(stream, 10, payload) != nil {
				return
			}
		case 1:
			var request struct {
				Type  string `json:"type"`
				Model string `json:"model"`
			}
			if json.Unmarshal(payload, &request) != nil || request.Type != "response.create" {
				return
			}
			s.mu.Lock()
			s.counts["/v1/responses (ws response.create)"]++
			config := s.config
			s.mu.Unlock()
			id := fmt.Sprintf("resp_mock_%d", turn)
			for _, event := range []object{
				{"type": "response.output_text.delta", "item_id": "msg_mock", "output_index": 0, "content_index": 0, "delta": "mock OK"},
				{"type": "response.completed", "response": mockResponse(request.Model, id, config)},
			} {
				data, err := json.Marshal(event)
				if err != nil || writeFrame(stream, 1, data) != nil {
					return
				}
			}
		default:
			return
		}
	}
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var header [2]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	op := header[0] & 15
	size := int(header[1] & 127)
	if header[0]&0xf0 != 0x80 || header[1]&0x80 == 0 || size == 127 || (op >= 8 && size > 125) {
		return 0, nil, fmt.Errorf("unsupported client frame")
	}
	if size == 126 {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return 0, nil, err
		}
		size = int(binary.BigEndian.Uint16(header[:]))
	}
	var mask [4]byte
	if _, err := io.ReadFull(r, mask[:]); err != nil {
		return 0, nil, err
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return 0, nil, err
	}
	for i := range data {
		data[i] ^= mask[i%4]
	}
	return op, data, nil
}

func writeFrame(w *bufio.ReadWriter, op byte, payload []byte) error {
	header := []byte{0x80 | op, byte(len(payload))}
	if len(payload) >= 126 {
		header = []byte{0x80 | op, 126, byte(len(payload) >> 8), byte(len(payload))}
	}
	if _, err := w.Write(header); err != nil {
		return err
	}
	if _, err := w.Write(payload); err != nil {
		return err
	}
	return w.Flush()
}
