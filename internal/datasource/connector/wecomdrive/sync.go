package wecomdrive

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/datasource"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/utils"
)

type syncRun struct {
	api               *client
	handler           datasource.StreamHandler
	limit             int64
	seen              map[string]bool
	excluded          map[string]bool
	listingFailed     bool
	docQuotaExhausted bool
	cursor            *types.SyncCursor
	pending           int
	lastSave          time.Time
}

// excludedExternalIDSet extracts the admin-deleted document exclusion set from
// cfg.Settings["excluded_external_ids"]. Entries may be external IDs
// ("wecom_drive:<id>"), connector keys ("doc:<id>"), raw file IDs, or docids.
func excludedExternalIDSet(cfg *types.DataSourceConfig) map[string]bool {
	if cfg == nil || cfg.Settings == nil {
		return nil
	}
	raw, ok := cfg.Settings["excluded_external_ids"]
	if !ok || raw == nil {
		return nil
	}
	out := map[string]bool{}
	switch list := raw.(type) {
	case []string:
		for _, v := range list {
			if s := strings.TrimSpace(v); s != "" {
				out[s] = true
			}
		}
	case []any:
		for _, item := range list {
			if s, ok := item.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					out[s] = true
				}
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isExcludedDiskItem(excluded map[string]bool, f diskItem, item types.FetchedItem) bool {
	if len(excluded) == 0 {
		return false
	}
	if excluded[item.ExternalID] || excluded[f.key()] || excluded[f.ID] {
		return true
	}
	if f.DocID != "" && excluded[f.DocID] {
		return true
	}
	return false
}

// FetchStream starts only from explicit selections. Search results do not
// define a sync scope. No disappearance implies deletion.
func (c *Connector) FetchStream(
	ctx context.Context, cfg *types.DataSourceConfig, old *types.SyncCursor, h datasource.StreamHandler,
) (*types.SyncCursor, error) {
	if err := validateSelection(cfg); err != nil {
		return nil, err
	}
	api, err := c.connect(cfg)
	if err != nil {
		return nil, err
	}
	defer api.http.CloseIdleConnections()
	if err := api.authenticate(ctx); err != nil {
		return nil, err
	}

	next := &types.SyncCursor{
		ConnectorCursor: map[string]any{},
		LastSchemaHash:  fmt.Sprintf("%x", sha256.Sum256([]byte(api.botID))),
	}
	if old != nil && old.LastSchemaHash == next.LastSchemaHash {
		for key, value := range old.ConnectorCursor {
			next.ConnectorCursor[key] = value
		}
	}
	run := syncRun{
		api: api, handler: h, limit: utils.GetMaxFileSize(), seen: map[string]bool{},
		excluded: excludedExternalIDSet(cfg),
		cursor:   next, lastSave: time.Now(),
	}
	labels, _ := cfg.Settings["wecom_names"].(map[string]any)
	for _, key := range cfg.ResourceIDs {
		kind, id, _ := strings.Cut(key, ":")
		// Saved picker labels are for display and missing paths only. They
		// never determine what to read or replace a file metadata request.
		label, _ := labels[key].(map[string]any)
		name, _ := label["name"].(string)
		dir, _ := label["path"].(string)
		selected := diskItem{ID: id, Type: kind, Name: name, Path: dir}
		if err := run.visit(ctx, selected, key); err != nil {
			return nil, err
		}
	}
	// A directory we couldn't list may contain previously synced files.
	// Keep their fingerprints until a complete traversal establishes scope.
	if !run.listingFailed {
		for key := range next.ConnectorCursor {
			if !run.seen[key] {
				delete(next.ConnectorCursor, key)
			}
		}
	}
	next.LastSyncTime = time.Now().UTC()
	if err := run.checkpoint(ctx); err != nil {
		return nil, err
	}
	return next, ctx.Err()
}

func (r *syncRun) checkpoint(ctx context.Context) error {
	if r.pending == 0 {
		return nil
	}
	if err := r.handler.Checkpoint(ctx, r.cursor); err != nil {
		return err
	}
	r.pending, r.lastSave = 0, time.Now()
	return nil
}

func (r *syncRun) visit(ctx context.Context, f diskItem, root string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key := f.key()
	if r.seen[key] {
		return nil
	}
	r.seen[key] = true
	if f.directory() {
		cursors := map[string]bool{}
		for cursor := ""; ; {
			children, next, err := r.api.readFilesPage(ctx, key, cursor, maxDrivePageSize, cursors)
			if err != nil {
				r.listingFailed = true
				return r.failed(ctx, f, root, err)
			}
			for _, child := range children {
				if child.Path == "" && f.Name != "" {
					child.Path = f.folder() + "/" + datasource.SanitizeFileName(f.Name) + "/" + child.Name
				}
				if err := r.visit(ctx, child, root); err != nil {
					return err
				}
			}
			if next == "" {
				return nil
			}
			// A later page can fail independently. Persist the accepted files
			// before fetching it, even if the last batch was small.
			if err := r.checkpoint(ctx); err != nil {
				return err
			}
			cursor = next
		}
	}
	if key == root {
		// A directly selected leaf needs fresh metadata. Directory listings
		// already carry the same fields and require no per-child lookup.
		var result struct {
			File diskItem `json:"file"`
		}
		if err := r.api.call(ctx, "/disk/files/get", map[string]string{"file_id": f.ID}, &result); err != nil {
			return r.failed(ctx, f, root, err)
		}
		if !result.File.normalize() || result.File.key() != key {
			return r.failed(ctx, f, root, errors.New("WeCom file is missing or its type has changed"))
		}
		f = result.File
	}

	item := f.item(root)
	// Never re-ingest documents explicitly deleted & blocked by an admin via
	// feedback review, even after edits in WeDrive or a forced full sync.
	if isExcludedDiskItem(r.excluded, f, item) {
		datasource.RecordUnchangedItem(r.handler)
		return nil
	}
	// Skip unchanged items before fetching content so incremental syncs do not
	// re-read already-synced online documents and burn WeCom's daily 20-doc
	// quota (640459). Online docs without update_time still fall back to
	// content hashing below.
	fingerprint := metadataFingerprint(f, item)
	if fingerprint != "" && r.cursor.ConnectorCursor[key] == fingerprint {
		datasource.RecordUnchangedItem(r.handler)
		return nil
	}
	// Once WeCom's per-user daily online-doc quota (640459) is hit, skip
	// remaining online-doc reads immediately without wasting API calls or
	// triggering rate limits (850005), while still downloading uploaded files.
	if f.Type != "file" && r.docQuotaExhausted {
		return r.failed(ctx, f, root, docDailyLimit)
	}
	data, err := r.api.read(ctx, f, r.limit)
	if err != nil {
		if f.Type != "file" && errors.Is(err, docDailyLimit) {
			r.docQuotaExhausted = true
		}
		return r.failed(ctx, f, root, err)
	}
	if len(data) == 0 {
		return r.failed(ctx, f, root, errors.New("empty WeCom file"))
	}
	if int64(len(data)) > r.limit {
		return r.failed(ctx, f, root, errTooLarge)
	}
	if fingerprint == "" {
		h := sha256.New()
		h.Write([]byte(item.FileName + "\x00"))
		h.Write(data)
		fingerprint = fmt.Sprintf("%x", h.Sum(nil))
		if r.cursor.ConnectorCursor[key] == fingerprint {
			datasource.RecordUnchangedItem(r.handler)
			return nil
		}
	}
	item.Content = data
	if err := r.handler.Emit(ctx, item); err != nil {
		if errors.Is(err, datasource.ErrItemIngestFailed) {
			return nil
		}
		return err
	}
	r.cursor.ConnectorCursor[key] = fingerprint
	r.pending++
	if r.pending >= 25 || time.Since(r.lastSave) >= 30*time.Second {
		return r.checkpoint(ctx)
	}
	return nil
}

func (r *syncRun) failed(ctx context.Context, f diskItem, root string, cause error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	item := f.item(root)
	item.Metadata["error"] = cause.Error()
	switch {
	case errors.Is(cause, errTooLarge):
		item.Metadata["error_reason_code"] = "wecom_drive_file_too_large"
	case errors.Is(cause, docNotJoined):
		item.Metadata["error_reason_code"] = "wecom_drive_doc_not_joined"
		item.Metadata["error_reason"] = "机器人创建者暂未加入该在线文档（640008），请先在企业微信中打开/加入该文档后重试。"
	case errors.Is(cause, docDailyLimit):
		item.Metadata["error_reason_code"] = "wecom_drive_daily_limit_exceeded"
		item.Metadata["error_reason"] = "当前用户通过机器人读取在线文档内容已超过当日最大次数限制（640459），请次日配额重置后重试。"
	case errors.Is(cause, authExpired):
		item.Metadata["error_reason_code"] = "wecom_drive_auth_expired"
		item.Metadata["error_reason"] = "企业微信能力授权已过期或不可用（850003），请在机器人授权管理中续期。"
	case errors.Is(cause, rateLimited):
		item.Metadata["error_reason_code"] = "wecom_drive_rate_limited"
		item.Metadata["error_reason"] = "超过企业微信机器人接口调用频率限制（850005），系统稍后将自动重试。"
	}
	if err := r.handler.Emit(ctx, item); err != nil && !errors.Is(err, datasource.ErrItemIngestFailed) {
		return err
	}
	// Stop using this bot once the client exhausts its bounded retries.
	// Keep progress for the task retry.
	if errors.Is(cause, rateLimited) {
		return errors.Join(cause, r.checkpoint(ctx))
	}
	return nil
}

func (f diskItem) item(root string) types.FetchedItem {
	name := f.Name
	if name == "" {
		name = "WeCom Drive " + f.Type
	}
	ext := ".md"
	base := name
	if f.Type == "file" {
		ext = path.Ext(name)
		base = strings.TrimSuffix(name, ext)
	}
	filename := datasource.SanitizeFileName(base) + ext
	if dir := f.folder(); dir != "" {
		filename = dir + "/" + filename
	}
	item := types.FetchedItem{
		ExternalID: types.ConnectorTypeWecomDrive + ":" + f.ID, SourceResourceID: root,
		Title: name, FileName: filename, ContentType: mime.TypeByExtension(ext),
		CreatedAt: wecomTime(f.Created), UpdatedAt: wecomTime(f.Updated),
		Metadata: map[string]string{"channel": types.ChannelWecomDrive},
	}
	// Keep only the canonical document link, never a copied sharing grant.
	u, err := url.Parse(f.DocURL)
	if err == nil && u.Scheme == "https" && u.Host == "doc.weixin.qq.com" && u.User == nil && u.Path != "" {
		u.RawQuery, u.Fragment, u.ForceQuery = "", "", false
		item.Metadata["source_url"] = types.ValidSourceURL(u.String())
	}
	return item
}

// metadataFingerprint produces the exact cursor fingerprint used by FetchStream
// to skip unchanged items before fetching content. Returns "" when update_time
// is absent or unparseable.
func metadataFingerprint(f diskItem, item types.FetchedItem) string {
	if item.UpdatedAt.IsZero() {
		return ""
	}
	var version string
	if f.Type == "file" {
		version = fmt.Sprintf("%s\n%s\n%d", item.FileName, f.Updated, f.Size)
	} else {
		version = fmt.Sprintf("%s\n%s", item.FileName, f.Updated)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(version)))
}

// BaselineSeedSummary summarizes a metadata-only baseline cursor seeding run.
type BaselineSeedSummary struct {
	DirectoriesVisited     int      `json:"directories_visited"`
	TotalFiles             int      `json:"total_files"`
	OnlineDocs             int      `json:"online_docs"`
	UploadedFiles          int      `json:"uploaded_files"`
	Seeded                 int      `json:"seeded"`
	NewlySeeded            int      `json:"newly_seeded"`
	PreservedWithoutTime   int      `json:"preserved_without_time"`
	MissingUpdatedAt       int      `json:"missing_updated_at"`
	SampleMissingUpdatedAt []string `json:"sample_missing_updated_at,omitempty"`
	ListErrors             []string `json:"list_errors,omitempty"`
	CursorEntriesBefore    int      `json:"cursor_entries_before"`
	CursorEntriesAfter     int      `json:"cursor_entries_after"`
}

// SeedBaselineCursor traverses the configured WeCom Drive selections using
// metadata-only APIs (/disk/files/list and /disk/files/get) without reading
// online document contents or downloading files (consuming zero daily doc-read
// quota). The returned SyncCursor matches FetchStream's exact metadata
// fingerprints so subsequent incremental syncs skip unchanged historical files
// and only ingest newly added or modified documents.
func (c *Connector) SeedBaselineCursor(
	ctx context.Context, cfg *types.DataSourceConfig, old *types.SyncCursor,
) (*types.SyncCursor, *BaselineSeedSummary, error) {
	if err := validateSelection(cfg); err != nil {
		return nil, nil, err
	}
	api, err := c.connect(cfg)
	if err != nil {
		return nil, nil, err
	}
	defer api.http.CloseIdleConnections()
	if err := api.authenticate(ctx); err != nil {
		return nil, nil, err
	}

	next := &types.SyncCursor{
		ConnectorCursor: map[string]any{},
		LastSchemaHash:  fmt.Sprintf("%x", sha256.Sum256([]byte(api.botID))),
	}
	summary := &BaselineSeedSummary{}
	if old != nil && old.LastSchemaHash == next.LastSchemaHash {
		summary.CursorEntriesBefore = len(old.ConnectorCursor)
		for key, value := range old.ConnectorCursor {
			next.ConnectorCursor[key] = value
		}
	}

	seen := map[string]bool{}
	excluded := excludedExternalIDSet(cfg)
	listingFailed := false
	labels, _ := cfg.Settings["wecom_names"].(map[string]any)

	var walk func(f diskItem, root string) error
	walk = func(f diskItem, root string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		key := f.key()
		if seen[key] {
			return nil
		}
		seen[key] = true
		if f.directory() {
			summary.DirectoriesVisited++
			cursors := map[string]bool{}
			for cursor := ""; ; {
				children, nextCursor, err := api.readFilesPage(ctx, key, cursor, maxDrivePageSize, cursors)
				if err != nil {
					listingFailed = true
					summary.ListErrors = append(summary.ListErrors, fmt.Sprintf("%s: %v", key, err))
					if errors.Is(err, rateLimited) {
						return err
					}
					return nil
				}
				for _, child := range children {
					if child.Path == "" && f.Name != "" {
						child.Path = f.folder() + "/" + datasource.SanitizeFileName(f.Name) + "/" + child.Name
					}
					if err := walk(child, root); err != nil {
						return err
					}
				}
				if nextCursor == "" {
					return nil
				}
				cursor = nextCursor
			}
		}
		if key == root {
			var result struct {
				File diskItem `json:"file"`
			}
			if err := api.call(ctx, "/disk/files/get", map[string]string{"file_id": f.ID}, &result); err != nil {
				listingFailed = true
				summary.ListErrors = append(summary.ListErrors, fmt.Sprintf("%s: %v", key, err))
				if errors.Is(err, rateLimited) {
					return err
				}
				return nil
			}
			if !result.File.normalize() || result.File.key() != key {
				listingFailed = true
				summary.ListErrors = append(summary.ListErrors, fmt.Sprintf("%s: missing or type changed", key))
				return nil
			}
			f = result.File
		}

		summary.TotalFiles++
		if f.Type == "file" {
			summary.UploadedFiles++
		} else {
			summary.OnlineDocs++
		}

		item := f.item(root)
		if isExcludedDiskItem(excluded, f, item) {
			delete(next.ConnectorCursor, key)
			return nil
		}
		fp := metadataFingerprint(f, item)
		if fp == "" {
			if _, ok := next.ConnectorCursor[key]; ok {
				summary.PreservedWithoutTime++
			} else {
				summary.MissingUpdatedAt++
				if len(summary.SampleMissingUpdatedAt) < 10 {
					summary.SampleMissingUpdatedAt = append(summary.SampleMissingUpdatedAt, item.FileName)
				}
			}
			return nil
		}
		if next.ConnectorCursor[key] != fp {
			summary.NewlySeeded++
		}
		next.ConnectorCursor[key] = fp
		summary.Seeded++
		return nil
	}

	for _, key := range cfg.ResourceIDs {
		kind, id, _ := strings.Cut(key, ":")
		label, _ := labels[key].(map[string]any)
		name, _ := label["name"].(string)
		dir, _ := label["path"].(string)
		selected := diskItem{ID: id, Type: kind, Name: name, Path: dir}
		if err := walk(selected, key); err != nil {
			summary.CursorEntriesAfter = len(next.ConnectorCursor)
			return next, summary, err
		}
	}

	if !listingFailed {
		for key := range next.ConnectorCursor {
			if !seen[key] {
				delete(next.ConnectorCursor, key)
			}
		}
	}
	next.LastSyncTime = time.Now().UTC()
	summary.CursorEntriesAfter = len(next.ConnectorCursor)
	return next, summary, ctx.Err()
}
