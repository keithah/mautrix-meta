package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
)

// groupRef is a joined group as reported by a discovery query.
type groupRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

// listJoinedGroups tries the known group-discovery queries until one returns
// group nodes. Result is sorted by name and printed with ids for -group-id.
func listJoinedGroups(ctx context.Context, cli *messagix.Client, outDir string) error {
	candidates := []struct {
		doc  string
		vars map[string]any
	}{
		{"GroupsLeftRailYourGroupsPaginatedQuery", map[string]any{"count": 20, "cursor": nil, "scale": 1}},
		{"GroupsCometAllJoinedGroupsSectionPaginationQuery", map[string]any{"count": 20, "cursor": nil, "scale": 1}},
	}
	var lastErr error
	for _, c := range candidates {
		doc, ok := graphql.GraphQLDocs[c.doc]
		if !ok {
			continue
		}
		// Paginate: hundreds of groups need cursor following.
		byID := map[string]groupRef{}
		var cursor any
		for page := 0; page < 50; page++ {
			vars := map[string]any{"count": 20, "cursor": cursor, "scale": 1}
			resp, body, err := cli.GetHTTP().MakeGraphQLRequestWithDoc(ctx, c.doc, doc, vars)
			if err != nil {
				lastErr = fmt.Errorf("%s: %w", c.doc, err)
				fmt.Fprintf(os.Stderr, "  %s failed: %v\n", c.doc, err)
				break
			}
			fmt.Printf("  %s page %d: HTTP %d, %d bytes\n", c.doc, page, resp.StatusCode, len(body))
			saveRedacted(outDir, fmt.Sprintf("groups-%s-p%d.json", c.doc, page), body)
			for _, g := range extractGroups(body) {
				if _, dup := byID[g.ID]; !dup {
					byID[g.ID] = g
				}
			}
			ec, hasNext := extractPageInfo(body)
			if !hasNext || ec == "" || ec == cursor {
				break
			}
			cursor = ec
		}
		if len(byID) == 0 {
			continue
		}
		groups := make([]groupRef, 0, len(byID))
		for _, g := range byID {
			groups = append(groups, g)
		}
		sort.Slice(groups, func(i, j int) bool { return groups[i].Name < groups[j].Name })
		fmt.Printf("  %d joined groups:\n", len(groups))
		for _, g := range groups {
			fmt.Printf("    %-12s  %s\n", g.ID, g.Name)
		}
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("no group discovery query returned groups")
}

// extractPageInfo pulls end_cursor/has_next_page from any payload.
func extractPageInfo(body []byte) (string, bool) {
	var root any
	if json.Unmarshal(body, &root) != nil {
		merged, err := mergeIfStreamed(body)
		if err != nil || json.Unmarshal(merged, &root) != nil {
			return "", false
		}
	}
	var ec string
	var hasNext bool
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			if v2, ok := t["end_cursor"].(string); ok && v2 != "" && ec == "" {
				ec = v2
				hasNext, _ = t["has_next_page"].(bool)
				return
			}
			for _, child := range t {
				walk(child)
			}
		case []any:
			for _, child := range t {
				walk(child)
			}
		}
	}
	walk(root)
	return ec, hasNext
}

// extractGroups walks any JSON document collecting {id,name} pairs that look
// like groups (numeric/b64 id plus a name, inside a groups-ish container).
func extractGroups(body []byte) []groupRef {
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		// streamed: merge first
		if merged, mErr := mergeIfStreamed(body); mErr == nil {
			if json.Unmarshal(merged, &root) != nil {
				return nil
			}
		} else {
			return nil
		}
	}
	seen := map[string]groupRef{}
	var walk func(v any, key string)
	walk = func(v any, key string) {
		switch t := v.(type) {
		case map[string]any:
			if name, ok := t["name"].(string); ok {
				id := firstString(t, "id", "__id")
				if id != "" && name != "" && looksLikeGroupKey(key, t) {
					if _, dup := seen[id]; !dup {
						seen[id] = groupRef{ID: id, Name: name, URL: firstString(t, "url", "wwwURL")}
					}
				}
			}
			for k, child := range t {
				walk(child, k)
			}
		case []any:
			for _, child := range t {
				walk(child, key)
			}
		}
	}
	walk(root, "")
	out := make([]groupRef, 0, len(seen))
	for _, g := range seen {
		out = append(out, g)
	}
	return out
}

func looksLikeGroupKey(key string, node map[string]any) bool {
	lk := strings.ToLower(key)
	if strings.Contains(lk, "group") {
		return true
	}
	// Groups carry member counts / privacy; profiles don't.
	for _, f := range []string{"group_member_count", "group_privacy", "member_count", "group_visibility"} {
		if _, ok := node[f]; ok {
			return true
		}
	}
	if tn, ok := node["__typename"].(string); ok && strings.Contains(tn, "Group") {
		return true
	}
	return false
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}
