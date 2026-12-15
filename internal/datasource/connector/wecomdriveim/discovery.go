package wecomdriveim

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/Tencent/WeKnora/internal/datasource"
	"github.com/Tencent/WeKnora/internal/types"
)

const maxTitleLookups = 200

func identity(f file) string {
	if f.DocID != "" {
		return f.DocID
	}
	return f.ID
}
func located(f file) bool { return f.SpaceID != "" && strings.Contains(f.Path, "/") }

// Search without keywords omits documents and can return aliases with hidden
// paths. Search each keyword separately (combining keywords changes the results),
// then resolve hidden paths by title. Every result still needs exact scope checks.
// This is best-effort discovery, never a complete inventory or deletion signal.
func discover(ctx context.Context, cli *apiClient, s settings, rs []root, h datasource.StreamHandler) ([]file, error) {
	all, candidates := map[string]file{}, map[string]file{}
	report := types.SyncDiscoveryResult{Keywords: s.SearchKeywords}
	baseline := 0
	searches := map[string]bool{}
	publish := func() error {
		report.Found, report.Matched = len(all), len(candidates)
		report.Recovered = len(candidates) - baseline
		report.Unlocated = 0
		for _, f := range all {
			if !located(f) {
				report.Unlocated++
			}
		}
		if progress, ok := h.(interface {
			ReportDiscovery(context.Context, types.SyncDiscoveryResult) error
		}); ok {
			return progress.ReportDiscovery(ctx, report)
		}
		return nil
	}
	search := func(keyword string) error {
		if searches[keyword] {
			return nil
		}
		searches[keyword] = true
		cursor, seen := "", map[string]bool{}
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			if report.Queries >= 1000 {
				return errors.New("搜索超过 1000 次请求，请缩小同步范围；本次未写入文档")
			}
			params := map[string]any{"search_type": "file", "limit": 100, "cursor": cursor, "sort_by": "modify_time", "sort_order": "asc"}
			if keyword != "" {
				params["keywords"] = []string{keyword}
			}
			var r struct {
				Files   []file `json:"files"`
				HasMore bool   `json:"has_more"`
				Next    string `json:"next_cursor"`
			}
			report.Queries++
			if err := cli.call(ctx, "/disk/files/search", params, &r); err != nil {
				return err
			}
			for _, f := range r.Files {
				if f.Type == "folder" {
					continue
				}
				id := identity(f)
				if id == "" {
					return errors.New("微盘搜索返回缺少 ID 的文件")
				}
				old, exists := all[id]
				if !exists || (!located(old) && located(f)) {
					all[id] = f
				}
				dest, _, err := destination(f, rs)
				if err != nil {
					return err
				}
				if dest != "" {
					if f.ID == "" {
						return errors.New("微盘搜索返回缺少 ID 的文件")
					}
					// Stable document identity collapses different search references.
					previous, exists := candidates[id]
					if !exists || f.Path < previous.Path || (f.Path == previous.Path && f.ID < previous.ID) {
						candidates[id] = f
					}
				}
			}
			if len(candidates) > 5000 {
				return errors.New("单次同步目录超过 5000 份文档，请拆分数据源")
			}
			if keyword == "" {
				baseline = len(candidates)
			}
			if err := publish(); err != nil {
				return err
			}
			if !r.HasMore && r.Next == "" {
				break
			}
			if r.Next == "" || seen[r.Next] {
				return errors.New("微盘分页未完成或游标重复，请重试")
			}
			seen[r.Next], cursor = true, r.Next
		}
		return nil
	}
	if err := search(""); err != nil {
		return nil, err
	}
	for _, keyword := range s.SearchKeywords {
		if err := search(keyword); err != nil {
			return nil, err
		}
	}
	// Only lookup hidden paths, not every already located file outside our roots.
	// A bounded worklist also handles additional hidden references from a lookup.
	for lookups := 0; ; lookups++ {
		titles := []string{}
		for _, f := range all {
			name := strings.TrimSpace(f.Name)
			if !located(f) && name != "" && !searches[name] {
				titles = append(titles, name)
			}
		}
		if len(titles) == 0 {
			break
		}
		if lookups >= maxTitleLookups {
			report.LookupLimitReached = true
			break
		}
		sort.Strings(titles)
		if err := search(titles[0]); err != nil {
			return nil, err
		}
	}
	if err := publish(); err != nil {
		return nil, err
	}
	list := make([]file, 0, len(candidates))
	for _, f := range candidates {
		list = append(list, f)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Path == list[j].Path {
			return identity(list[i]) < identity(list[j])
		}
		return list[i].Path < list[j].Path
	})
	return list, nil
}
