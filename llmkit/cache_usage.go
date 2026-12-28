package llmkit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

// Normalize provider usage before the SDK discards fields it does not recognize.
type cacheUsageHTTPClient struct {
	next openai.HTTPDoer
}

func (client cacheUsageHTTPClient) Do(request *http.Request) (*http.Response, error) {
	boundary, _ := request.Context().Value(streamBoundaryKey{}).(*streamBoundary)
	response, err := client.next.Do(request)
	if err != nil || response.StatusCode < 200 || response.StatusCode >= 300 || response.Body == nil {
		return response, err
	}
	if boundary != nil || strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		if boundary != nil {
			*boundary = streamBoundary{observed: true}
		}
		watch := watchFor(request.Context())
		if watch != nil && boundary != nil {
			watch.mu.Lock()
			watch.headers = true
			watch.mu.Unlock()
		}
		response.Body = &cacheUsageStream{watch: watch, body: response.Body, reader: bufio.NewReader(response.Body), boundary: boundary}
		return response, nil
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		return nil, err
	}
	body = normalizeCacheUsage(body)
	response.Body = io.NopCloser(bytes.NewReader(body))
	response.ContentLength = int64(len(body))
	return response, nil
}

func normalizeCacheUsage(body []byte) []byte {
	var payload map[string]json.RawMessage
	if json.Unmarshal(body, &payload) != nil {
		return body
	}
	var usage map[string]json.RawMessage
	if json.Unmarshal(payload["usage"], &usage) != nil || usage == nil {
		return body
	}
	var hits int
	raw, exists := usage["prompt_cache_hit_tokens"]
	if !exists || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &hits) != nil || hits < 0 {
		return body
	}
	var details map[string]json.RawMessage
	if rawDetails := usage["prompt_tokens_details"]; len(rawDetails) > 0 {
		if json.Unmarshal(rawDetails, &details) != nil {
			return body
		}
	}
	if details == nil {
		details = make(map[string]json.RawMessage)
	}
	if cached, exists := details["cached_tokens"]; exists && !bytes.Equal(bytes.TrimSpace(cached), []byte("null")) {
		return body
	}
	details["cached_tokens"] = raw
	usage["prompt_tokens_details"], _ = json.Marshal(details)
	payload["usage"], _ = json.Marshal(usage)
	result, _ := json.Marshal(payload)
	return result
}

// Transform one SSE line at a time so text remains available as it arrives.
type cacheUsageStream struct {
	watch    *streamWatch
	body     io.ReadCloser
	reader   *bufio.Reader
	pending  []byte
	err      error
	boundary *streamBoundary
}

func (stream *cacheUsageStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(stream.pending) == 0 && stream.err == nil {
		// The SDK consumes individual data lines and limits consecutive empty
		// messages. Handle SSE comments and separators here during long pauses.
		for {
			stream.pending, stream.err = stream.reader.ReadBytes('\n')
			if stream.err != nil || stream.watch == nil {
				break
			}
			if bytes.HasPrefix(stream.pending, []byte(":")) {
				stream.watch.activity(streamActivity{heartbeat: true})
				continue
			}
			if len(bytes.TrimSpace(stream.pending)) != 0 {
				break
			}
		}
		if bytes.HasPrefix(stream.pending, []byte("data:")) {
			data := bytes.TrimSpace(stream.pending[len("data:"):])
			done := bytes.Equal(data, []byte("[DONE]"))
			if done && stream.boundary != nil {
				stream.boundary.done = true
			}
			normalized := normalizeCacheUsage(data)
			// ReadBytes in the SDK drops a final line without a newline. A
			// complete frame still carries usable text even if the stream broke.
			completeTail := stream.err != nil && (done || json.Valid(data))
			if !bytes.Equal(data, normalized) || completeTail {
				stream.pending = append(append([]byte("data: "), normalized...), '\n')
			}
		}
	}
	n := copy(p, stream.pending)
	stream.pending = stream.pending[n:]
	if n > 0 {
		return n, nil
	}
	return 0, stream.err
}

func (stream *cacheUsageStream) Close() error {
	return stream.body.Close()
}
