package cpa

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/girayk/cpa-qwen-code/internal/pluginabi"
	"github.com/girayk/cpa-qwen-code/internal/pluginapi"
	"github.com/girayk/cpa-qwen-code/internal/qwencloud"
)

type rpcExecutorRequest struct {
	pluginapi.ExecutorRequest
	StreamID       string `json:"stream_id,omitempty"`
	HostCallbackID string `json:"host_callback_id,omitempty"`
}

type rpcExecutorStreamResponse struct {
	Headers http.Header `json:"headers,omitempty"`
}

func (p *Plugin) prepareUpstreamBody(payload []byte, model string, stream bool) ([]byte, error) {
	if len(payload) == 0 {
		return nil, pluginabi.NewError("invalid_request", "empty request payload", http.StatusBadRequest)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(payload, &obj); err != nil || obj == nil {
		return nil, pluginabi.NewError("invalid_request", "request payload must be a JSON object", http.StatusBadRequest)
	}
	encodedModel, err := json.Marshal(model)
	if err != nil {
		return nil, err
	}
	obj["model"] = encodedModel

	if stream {
		obj["stream"] = json.RawMessage("true")
	}

	// Ensure integer temperature values serialize with a decimal point (e.g. 1 -> 1.0),
	// matching qwencloud-cli's DashScope chat-client workaround.
	if rawTemp, ok := obj["temperature"]; ok {
		trimmed := strings.TrimSpace(string(rawTemp))
		if trimmed != "" && trimmed != "null" && !strings.ContainsAny(trimmed, ".eE") {
			if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
				obj["temperature"] = json.RawMessage(fmt.Sprintf("%d.0", n))
			}
		}
	}

	return json.Marshal(obj)
}

func mapUpstreamError(status int, body []byte, hdr http.Header) *pluginabi.Error {
	msg := strings.TrimSpace(string(body))
	if len(msg) > 600 {
		msg = msg[:600] + "..."
	}
	if msg == "" {
		msg = http.StatusText(status)
	}

	retryAfter := parseRetryAfter(hdr.Get("Retry-After"))
	lower := strings.ToLower(msg)

	switch status {
	case http.StatusUnauthorized:
		return pluginabi.NewError("invalid_api_key", msg, status)
	case http.StatusForbidden:
		if strings.Contains(lower, "quota") || strings.Contains(lower, "arrear") || strings.Contains(lower, "insufficient") {
			return &pluginabi.Error{Code: "insufficient_quota", Message: msg, HTTPStatus: status, CredentialScoped: true}
		}
		return pluginabi.NewError("permission_error", msg, status)
	case http.StatusNotFound:
		return pluginabi.NewError(pluginabi.ErrorCodeModelNotFound, msg, status)
	case http.StatusTooManyRequests:
		if strings.Contains(lower, "quota") || strings.Contains(lower, "credit") || strings.Contains(lower, "allocation") {
			return &pluginabi.Error{
				Code:              pluginabi.ErrorCodeCredentialQuota,
				Message:           msg,
				HTTPStatus:        status,
				RetryAfterSeconds: retryAfter,
				CredentialScoped:  true,
			}
		}
		return &pluginabi.Error{
			Code:              pluginabi.ErrorCodeTransientRateLimit,
			Message:           msg,
			HTTPStatus:        status,
			Retryable:         true,
			RetryAfterSeconds: retryAfter,
		}
	default:
		if status >= 400 && status < 500 {
			return &pluginabi.Error{Code: pluginabi.ErrorCodeRequestScoped, Message: msg, HTTPStatus: status}
		}
		return &pluginabi.Error{Code: "upstream_error", Message: msg, HTTPStatus: status, Retryable: true}
	}
}

func parseRetryAfter(val string) int {
	s := strings.TrimSpace(val)
	if s == "" {
		return 0
	}
	if secs, err := strconv.Atoi(s); err == nil && secs > 0 {
		return secs
	}
	if t, err := http.ParseTime(s); err == nil {
		if d := int(time.Until(t).Seconds()); d > 0 {
			return d
		}
	}
	return 0
}

func normalizeResponseModel(payload []byte, model string) []byte {
	if model == "" || len(payload) == 0 {
		return payload
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(payload, &obj) != nil || obj == nil {
		return payload
	}
	encoded, err := json.Marshal(model)
	if err != nil {
		return payload
	}
	obj["model"] = encoded
	updated, err := json.Marshal(obj)
	if err != nil {
		return payload
	}
	return updated
}

func normalizeSSELineModel(line []byte, model string) []byte {
	if model == "" || len(line) == 0 {
		return line
	}
	trimmed := bytes.TrimSpace(line)
	payload, ok := bytes.CutPrefix(trimmed, []byte("data:"))
	if !ok {
		return line
	}
	jsonPart := bytes.TrimSpace(payload)
	if len(jsonPart) == 0 || jsonPart[0] != '{' {
		return line
	}
	updated := normalizeResponseModel(jsonPart, model)
	if bytes.Equal(updated, jsonPart) {
		return line
	}
	ending := []byte{}
	if bytes.HasSuffix(line, []byte("\r\n")) {
		ending = []byte("\r\n")
	} else if bytes.HasSuffix(line, []byte("\n")) {
		ending = []byte("\n")
	}
	return append(append([]byte("data: "), updated...), ending...)
}

func (p *Plugin) doUpstream(model string, payload []byte, stream bool, storageJSON []byte) (*http.Response, string, error) {
	doc, err := parseCredential(storageJSON)
	if err != nil {
		return nil, "", pluginabi.NewError("invalid_api_key", "QwenCloud credential invalid: "+err.Error(), http.StatusUnauthorized)
	}
	cfg := p.Config()
	prefix := firstNonEmpty(doc.Prefix, cfg.ModelPrefix)
	cleanModel := CleanModelName(model, prefix)
	if cleanModel == "" {
		return nil, "", pluginabi.NewError("invalid_request", "model is required", http.StatusBadRequest)
	}

	body, err := p.prepareUpstreamBody(payload, cleanModel, stream)
	if err != nil {
		return nil, "", err
	}

	endpoint := ResolveChatCompletionsURL(doc, cfg)
	req, err := http.NewRequestWithContext(p.ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+doc.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}

	client := p.execHTTPClient(stream)
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", &pluginabi.Error{
			Code:       pluginabi.ErrorCodeTransientTransport,
			Message:    err.Error(),
			HTTPStatus: http.StatusBadGateway,
			Retryable:  true,
		}
	}
	return resp, cleanModel, nil
}

func (p *Plugin) handleExecute(raw []byte) (any, error) {
	var req pluginapi.ExecutorRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, fmt.Errorf("decode executor.execute: %w", err)
	}
	payload := req.Payload
	if len(payload) == 0 {
		payload = req.OriginalRequest
	}
	resp, cleanModel, err := p.doUpstream(req.Model, payload, false, req.StorageJSON)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, mapUpstreamError(resp.StatusCode, body, resp.Header)
	}

	body = normalizeResponseModel(body, cleanModel)
	headers := http.Header{}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		headers.Set("Content-Type", ct)
	}
	return pluginapi.ExecutorResponse{Payload: body, Headers: headers}, nil
}

func (p *Plugin) handleExecuteStream(raw []byte) (any, error) {
	var req rpcExecutorRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, fmt.Errorf("decode executor.execute_stream: %w", err)
	}
	payload := req.Payload
	if len(payload) == 0 {
		payload = req.OriginalRequest
	}
	resp, cleanModel, err := p.doUpstream(req.Model, payload, true, req.StorageJSON)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		return nil, mapUpstreamError(resp.StatusCode, body, resp.Header)
	}

	headers := http.Header{}
	headers.Set("Content-Type", "text/event-stream")
	headers.Set("Cache-Control", "no-cache")
	headers.Set("Connection", "keep-alive")

	streamID := strings.TrimSpace(req.StreamID)
	if streamID == "" {
		streamID = qwencloud.NewUUID()
	}

	go func() {
		defer resp.Body.Close()
		reader := bufio.NewReaderSize(resp.Body, 32*1024)
		for {
			line, readErr := reader.ReadBytes('\n')
			if len(line) > 0 {
				chunk := normalizeSSELineModel(line, cleanModel)
				if emitErr := p.emitStreamChunk(streamID, chunk); emitErr != nil {
					_ = p.closeStream(streamID, emitErr)
					return
				}
			}
			if readErr != nil {
				if readErr == io.EOF {
					_ = p.closeStream(streamID, nil)
				} else {
					_ = p.closeStream(streamID, readErr)
				}
				return
			}
		}
	}()

	return rpcExecutorStreamResponse{Headers: headers}, nil
}
