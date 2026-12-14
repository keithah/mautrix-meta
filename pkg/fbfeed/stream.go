package fbfeed

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// Comet streamed GraphQL responses arrive as newline-delimited JSON objects:
// a first chunk carrying data.partial, then $stream chunks with label+path,
// then a final chunk with extensions.is_final=true. MergeStreamLines folds
// them into one document: data deep-merged by path.
//
// This is the FB GroupsComet / NewsFeed shape (4-10 chunks per page).
// See pkg/messagix/graphql for the query docs.

type Part struct {
	Label      string            `json:"label,omitempty"`
	Path       []json.RawMessage `json:"path,omitempty"`
	Data       json.RawMessage   `json:"data,omitempty"`
	Errors     json.RawMessage   `json:"errors,omitempty"`
	Extensions json.RawMessage   `json:"extensions,omitempty"`
}

// SplitLines splits a streamed body into per-chunk JSON objects.
// A single-object body yields one line. Uses a decoder stream so both
// newline-delimited chunks and concatenated objects split correctly.
func SplitLines(body []byte) [][]byte {
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	var lines [][]byte
	for dec.More() {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			// Fall back to newline splitting for malformed tails.
			for _, line := range bytes.Split(body, []byte("\n")) {
				line = bytes.TrimSpace(line)
				if len(line) == 0 {
					continue
				}
				lines = append(lines, line)
			}
			return lines
		}
		lines = append(lines, raw)
	}
	if len(lines) > 0 {
		return lines
	}
	return [][]byte{body}
}

func pathStrings(path []json.RawMessage) ([]string, error) {
	out := make([]string, 0, len(path))
	for _, p := range path {
		var s string
		if err := json.Unmarshal(p, &s); err == nil {
			out = append(out, s)
			continue
		}
		var n int
		if err := json.Unmarshal(p, &n); err == nil {
			out = append(out, fmt.Sprintf("#%d", n))
			continue
		}
		return nil, fmt.Errorf("fbfeed: unsupported path element %s", string(p))
	}
	return out, nil
}

// setAt inserts val into doc at path segments (object keys or #idx array slots).
// Array slots: when doc at this position is not an array, a fresh array is
// created (streamed edges arrive with no seed elements).
// Leaf assignment deep-merges maps instead of replacing: a @defer chunk
// (e.g. page_info at node.group_feed) must not wipe earlier $stream edges.
// maxStreamIndex bounds a streamed #idx path, so a malformed payload
// cannot make the merger allocate an enormous slice.
const maxStreamIndex = 10000

func setAt(doc any, path []string, val any) any {
	if len(path) == 0 {
		if existing, ok := doc.(map[string]any); ok {
			if incoming, ok := val.(map[string]any); ok {
				for k, v := range incoming {
					existing[k] = setAt(existing[k], nil, v)
				}
				return existing
			}
		}
		return val
	}
	head, rest := path[0], path[1:]
	if len(head) > 0 && head[0] == '#' {
		idx := 0
		fmt.Sscanf(head[1:], "%d", &idx)
		if idx < 0 || idx > maxStreamIndex {
			// A malformed path must not panic or allocate a huge slice.
			return doc
		}
		arr, _ := doc.([]any)
		if arr == nil {
			arr = []any{}
		}
		for len(arr) <= idx {
			arr = append(arr, nil)
		}
		arr[idx] = setAt(arr[idx], rest, val)
		return arr
	}
	obj, _ := doc.(map[string]any)
	if obj == nil {
		obj = map[string]any{}
	}
	obj[head] = setAt(obj[head], rest, val)
	return obj
}

func b64Decode(s string) (string, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return string(b), nil
		}
	}
	return "", fmt.Errorf("not base64")
}

// MergeStreamLines merges a streamed Comet response body into a single JSON
// document. First chunks seed data; $stream chunks merge at their path.
func MergeStreamLines(body []byte) ([]byte, error) {
	lines := SplitLines(body)
	if len(lines) == 0 {
		return nil, fmt.Errorf("fbfeed: empty response body")
	}
	var root any
	var mergedErrs []json.RawMessage
	for i, raw := range lines {
		var part Part
		if err := json.Unmarshal(raw, &part); err != nil {
			return nil, fmt.Errorf("fbfeed: chunk %d is not valid JSON: %w", i, err)
		}
		if len(part.Errors) > 0 {
			mergedErrs = append(mergedErrs, part.Errors)
		}
		if i == 0 {
			// Seed: wrap the first chunk's data as {"data": ...} so the
			// merged document keeps the GraphQL envelope shape.
			var seed any
			if len(part.Data) > 0 {
				if err := json.Unmarshal(part.Data, &seed); err != nil {
					return nil, fmt.Errorf("fbfeed: chunk 0 data: %w", err)
				}
			}
			root = map[string]any{"data": seed}
			continue
		}
		if len(part.Path) == 0 || len(part.Data) == 0 {
			continue
		}
		segs, err := pathStrings(part.Path)
		if err != nil {
			return nil, err
		}
		var val any
		if err := json.Unmarshal(part.Data, &val); err != nil {
			return nil, fmt.Errorf("fbfeed: chunk %d data: %w", i, err)
		}
		root = setAt(root, append([]string{"data"}, segs...), val)
	}
	// Attach errors at top level if any chunk carried them.
	if len(mergedErrs) > 0 {
		if obj, ok := root.(map[string]any); ok {
			var all []any
			for _, e := range mergedErrs {
				// e is a JSON array of error objects.
				var arr []any
				if err := json.Unmarshal(e, &arr); err == nil {
					all = append(all, arr...)
				} else {
					var one any
					if err := json.Unmarshal(e, &one); err == nil {
						all = append(all, one)
					}
				}
			}
			obj["errors"] = all
			root = obj
		}
	}
	out, err := json.Marshal(root)
	if err != nil {
		return nil, err
	}
	return out, nil
}
