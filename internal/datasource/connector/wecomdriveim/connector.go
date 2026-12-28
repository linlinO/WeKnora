package wecomdriveim

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"github.com/Tencent/WeKnora/internal/datasource"
	"github.com/Tencent/WeKnora/internal/types"
)

const Type = "wecom_drive_im"
const DefaultSchedule = "CRON_TZ=Asia/Shanghai 0 0 1 * * *"

// ResolveChannel is tenant-scoped by the container. Credentials stay in the IM
// configuration; changing its secret requires no data-source migration.
type ResolveChannel func(context.Context, string) (botID, secret string, err error)
type Connector struct {
	resolve    ResolveChannel
	makeClient func(string, string) *apiClient
}

func NewConnector(resolve ResolveChannel) *Connector {
	return &Connector{resolve: resolve, makeClient: newClient}
}
func (*Connector) Type() string { return Type }

type Directory struct {
	Source string `json:"source"`
	Target string `json:"target"`
}
type settings struct {
	ChannelID      string      `json:"im_channel_id"`
	Directories    []Directory `json:"directories"`
	SearchKeywords []string    `json:"search_keywords"`
}
type file struct {
	ID       string `json:"id"`
	Name     string `json:"file_name"`
	Type     string `json:"type"`
	SpaceID  string `json:"space_id"`
	FolderID string `json:"folder_id"`
	Path     string `json:"path"`
	DocID    string `json:"docid"`
	URL      string `json:"doc_url"`
	Updated  string `json:"update_time"`
	Created  string `json:"create_time"`
}
type root struct {
	Directory
	File file
}

func configSettings(cfg *types.DataSourceConfig) (settings, error) {
	var s settings
	if cfg == nil {
		return s, errors.New("微盘配置不能为空")
	}
	values := cfg.Settings
	if len(values) == 0 {
		values = cfg.Credentials
	}
	b, _ := json.Marshal(values)
	if err := json.Unmarshal(b, &s); err != nil {
		return s, errors.New("微盘目录配置格式错误")
	}
	if s.ChannelID == "" {
		s.ChannelID, _ = cfg.Credentials["im_channel_id"].(string)
	}
	if s.ChannelID == "" {
		return s, errors.New("请选择已配置的企业微信机器人连接")
	}
	if len(s.Directories) == 0 || len(s.Directories) > 20 {
		return s, errors.New("请配置 1 至 20 个微盘目录")
	}
	keywords := []string{}
	seenKeywords := map[string]bool{}
	for _, keyword := range s.SearchKeywords {
		keyword = strings.TrimSpace(keyword)
		if len([]rune(keyword)) > 100 {
			return s, errors.New("每个补充搜索关键词不能超过 100 个字符")
		}
		if keyword != "" && !seenKeywords[keyword] {
			keywords = append(keywords, keyword)
			seenKeywords[keyword] = true
		}
	}
	if len(keywords) > 20 {
		return s, errors.New("最多配置 20 个补充搜索关键词")
	}
	s.SearchKeywords = keywords
	for i := range s.Directories {
		d := &s.Directories[i]
		d.Source = strings.TrimSpace(d.Source)
		d.Target = strings.Trim(strings.TrimSpace(d.Target), "/")
		if d.Source == "" || len(d.Source) > 500 {
			return s, errors.New("请填写有效的微盘目录链接或目录 ID")
		}
		if strings.Contains(d.Source, "://") {
			u, e := url.Parse(d.Source)
			if e != nil || u.Scheme != "https" || u.Host != "drive.weixin.qq.com" {
				return s, errors.New("目录链接必须来自 https://drive.weixin.qq.com")
			}
		}
		if !safePath(d.Target) || d.Target == "" {
			return s, errors.New("目标目录不能为空，且不能包含 .、.. 或反斜线")
		}
	}
	return s, nil
}
func safePath(p string) bool {
	if strings.ContainsAny(p, "\\\x00\r\n") || strings.HasPrefix(p, "/") {
		return false
	}
	for _, s := range strings.Split(p, "/") {
		if s == "." || s == ".." || s == "" {
			return false
		}
	}
	return true
}
func (c *Connector) connect(ctx context.Context, cfg *types.DataSourceConfig) (*apiClient, settings, error) {
	s, e := configSettings(cfg)
	if e != nil {
		return nil, s, e
	}
	if c.resolve == nil {
		return nil, s, errors.New("企业微信连接未初始化")
	}
	id, secret, e := c.resolve(ctx, s.ChannelID)
	if e != nil {
		return nil, s, e
	}
	return c.makeClient(id, secret), s, nil
}
func getFile(ctx context.Context, c *apiClient, source string) (file, error) {
	p := map[string]string{"file_id": source}
	if strings.HasPrefix(source, "https://") {
		p = map[string]string{"url": source}
	}
	var r struct {
		File file `json:"file"`
	}
	err := c.call(ctx, "/disk/files/get", p, &r)
	if err != nil {
		return r.File, err
	}
	if r.File.ID == "" || r.File.SpaceID == "" || r.File.Path == "" {
		return r.File, errors.New("微盘未返回完整目录信息，请确认机器人拥有目录访问权限")
	}
	return r.File, nil
}
func roots(ctx context.Context, c *apiClient, s settings) ([]root, error) {
	out := []root{}
	for _, d := range s.Directories {
		f, e := getFile(ctx, c, d.Source)
		if e != nil {
			return nil, e
		}
		if f.Type != "folder" {
			return nil, errors.New("同步源必须是微盘文件夹")
		}
		out = append(out, root{d, f})
	}
	return out, nil
}
func (c *Connector) Validate(ctx context.Context, cfg *types.DataSourceConfig) error {
	cli, s, e := c.connect(ctx, cfg)
	if e != nil {
		return e
	}
	_, e = roots(ctx, cli, s)
	return e
}
func (c *Connector) ListResources(ctx context.Context, cfg *types.DataSourceConfig, parent string) ([]types.Resource, error) {
	cli, s, e := c.connect(ctx, cfg)
	if e != nil {
		return nil, e
	}
	rs, e := roots(ctx, cli, s)
	if e != nil {
		return nil, e
	}
	out := []types.Resource{}
	for _, r := range rs {
		out = append(out, types.Resource{ExternalID: r.File.ID, Name: r.File.Path, Type: "folder", Description: r.Target})
	}
	return out, nil
}
func (*Connector) ResolveResourceAncestors(context.Context, *types.DataSourceConfig, []string) ([]string, error) {
	return []string{}, nil
}
func (c *Connector) FetchAll(ctx context.Context, cfg *types.DataSourceConfig, _ []string) ([]types.FetchedItem, error) {
	h := &collector{}
	_, e := c.FetchStream(ctx, cfg, nil, h)
	return h.items, e
}
func (c *Connector) FetchIncremental(ctx context.Context, cfg *types.DataSourceConfig, cur *types.SyncCursor) ([]types.FetchedItem, *types.SyncCursor, error) {
	h := &collector{}
	next, e := c.FetchStream(ctx, cfg, cur, h)
	return h.items, next, e
}

type collector struct{ items []types.FetchedItem }

func (h *collector) Emit(_ context.Context, i types.FetchedItem) error {
	h.items = append(h.items, i)
	return nil
}
func (*collector) Checkpoint(context.Context, *types.SyncCursor) error { return nil }

// File identity never includes the robot, so switching an authorized connection
// preserves existing knowledge IDs. No deletion is inferred from search absence.
func destination(f file, rs []root) (string, string, error) {
	dest, source := "", ""
	for _, r := range rs {
		prefix := strings.TrimSuffix(r.File.Path, "/") + "/"
		if f.SpaceID != r.File.SpaceID || !strings.HasPrefix(f.Path, prefix) {
			continue
		}
		rel := strings.TrimPrefix(f.Path, prefix)
		if !safePath(rel) {
			return "", "", errors.New("微盘文件路径包含非法目录")
		}
		target := path.Join(r.Target, rel) + ".md"
		if dest != "" && dest != target {
			return "", "", errors.New("同一文档匹配多个不同目标目录，请调整重叠目录配置")
		}
		dest, source = target, r.File.ID
	}
	return dest, source, nil
}
func (c *Connector) FetchStream(ctx context.Context, cfg *types.DataSourceConfig, old *types.SyncCursor, h datasource.StreamHandler) (*types.SyncCursor, error) {
	cli, s, e := c.connect(ctx, cfg)
	if e != nil {
		return nil, e
	}
	rs, e := roots(ctx, cli, s)
	if e != nil {
		return nil, e
	}
	list, e := discover(ctx, cli, s, rs, h)
	if e != nil {
		return nil, e
	}
	next := &types.SyncCursor{
		LastSyncTime:    time.Now().UTC(),
		ConnectorCursor: map[string]any{},
	}
	if old != nil {
		for k, v := range old.ConnectorCursor {
			next.ConnectorCursor[k] = v
		}
	}
	seenDocs := map[string]bool{}
	for _, f := range list {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		dest, source, e := destination(f, rs)
		if e != nil {
			return nil, e
		}
		external := f.DocID
		if external == "" {
			external = f.ID
		}
		if seenDocs[external] {
			continue
		}
		seenDocs[external] = true
		if isExcludedIMDoc(cfg, external, f.ID) {
			continue
		}
		item := types.FetchedItem{ExternalID: external, Title: f.Name, FileName: dest, ContentType: "text/markdown", URL: f.URL, SourceResourceID: source, Metadata: map[string]string{"channel": "wecom_drive_im", "source_url": f.URL, "source_path": f.Path, "wecom_file_id": f.ID}}
		loc := time.FixedZone("Asia/Shanghai", 8*3600)
		item.UpdatedAt, _ = time.ParseInLocation("2006-01-02 15:04:05", f.Updated, loc)
		item.CreatedAt, _ = time.ParseInLocation("2006-01-02 15:04:05", f.Created, loc)
		// Skip re-reading unchanged reports in incremental runs to preserve
		// WeCom's daily per-user online-doc quota (640459).
		metaFP := ""
		if strings.TrimSpace(f.Updated) != "" {
			metaFP = dest + "\n" + strings.TrimSpace(f.Updated)
		}
		if old != nil && metaFP != "" && old.ConnectorCursor[external] == metaFP {
			item.Metadata["unchanged_by_cursor"] = "true"
			if err := h.Emit(ctx, item); err != nil {
				return nil, err
			}
			continue
		}
		content, err := readDocument(ctx, cli, f)
		if err != nil {
			item.Metadata["error"] = err.Error()
			item.URL = ""
		} else {
			item.Content = []byte(fmt.Sprintf("# %s\n\n来源路径：%s\n\n来源链接：%s\n\n源更新时间：%s\n\n%s\n", f.Name, f.Path, f.URL, f.Updated, content))
			hash := sha256.Sum256(item.Content)
			item.Metadata["wecom_content_hash"] = hex.EncodeToString(hash[:])
			if metaFP != "" {
				next.ConnectorCursor[external] = metaFP
			}
		}
		if err := h.Emit(ctx, item); err != nil {
			return nil, err
		}
		if err := h.Checkpoint(ctx, next); err != nil {
			return nil, err
		}
	}
	return next, nil
}

type pageContent struct {
	ID       string          `json:"page_id"`
	Title    string          `json:"page_title"`
	Inner    string          `json:"content_file_inner"`
	FilePath json.RawMessage `json:"file_path"`
	Content  struct {
		Markdown string `json:"markdown_content"`
		Text     string `json:"text"`
	} `json:"content"`
}

func decodeContent(s string) string {
	var decoded string
	if json.Unmarshal([]byte(s), &decoded) == nil {
		return decoded
	}
	return s
}

// file_path is an x-wecom-file-save payload BEFORE the official CLI writes it
// locally: a content string or {content,content_encoding}, never a URL to fetch.
func savedContent(raw json.RawMessage) (string, error) {
	var s string
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	if json.Unmarshal(raw, &s) == nil {
		return decodeContent(s), nil
	}
	var f struct {
		Content  string `json:"content"`
		Encoding string `json:"content_encoding"`
	}
	if json.Unmarshal(raw, &f) != nil {
		return "", errors.New("企业微信大文档内容格式错误")
	}
	if f.Encoding == "base64" {
		b, e := base64.StdEncoding.DecodeString(f.Content)
		if e != nil {
			return "", errors.New("企业微信大文档解码失败")
		}
		return decodeContent(string(b)), nil
	}
	if f.Encoding != "" && f.Encoding != "utf8" && f.Encoding != "utf-8" {
		return "", errors.New("不支持的企业微信正文编码")
	}
	return decodeContent(f.Content), nil
}

var tableRE = regexp.MustCompile(`(?is)<table\b[^>]*>.*?</table>`)

func normalizeMarkdown(s string) (string, error) {
	s = decodeContent(s)
	var convertErr error
	conv := converter.NewConverter(converter.WithPlugins(base.NewBasePlugin(), commonmark.NewCommonmarkPlugin(), table.NewTablePlugin()))
	s = tableRE.ReplaceAllStringFunc(s, func(table string) string {
		md, e := conv.ConvertString(table)
		if e != nil {
			convertErr = e
		}
		return md
	})
	if convertErr != nil {
		return "", errors.New("报告表格转换失败")
	}
	if strings.TrimSpace(s) == "" {
		return "", errors.New("文档正文为空，未覆盖知识库现有内容")
	}
	// Rich embedded databases are not static report tables. Fail explicitly
	// rather than declaring an incomplete report ready for questions.
	if strings.Contains(s, "<database") || strings.Contains(s, "<smart-table") {
		return "", errors.New("报告包含嵌入式数据库，请先转换为正文或静态表格")
	}
	return s, nil
}
func readDocument(ctx context.Context, c *apiClient, f file) (string, error) {
	if f.DocID == "" {
		return "", errors.New("此文件不是在线文档，本同步源仅支持在线报告")
	}
	if f.Type == "smartpage" || strings.HasPrefix(f.DocID, "a1_") || strings.HasPrefix(f.DocID, "b1_") {
		var tree struct {
			Pages []pageContent `json:"pages"`
		}
		if e := c.call(ctx, "/smartpage/pages/get", map[string]string{"docid": f.DocID}, &tree); e != nil {
			return "", e
		}
		if len(tree.Pages) == 0 || len(tree.Pages) > 500 {
			return "", errors.New("智能文档页面数量无效或超过 500 页")
		}
		parts := []string{}
		seen := map[string]bool{}
		for _, p := range tree.Pages {
			if p.ID == "" || seen[p.ID] {
				return "", errors.New("智能文档页面 ID 缺失或重复")
			}
			seen[p.ID] = true
			var r struct {
				Pages []pageContent `json:"pages"`
			}
			if e := c.call(ctx, "/smartpage/pages/get", map[string]string{"docid": f.DocID, "page_id": p.ID, "content_type": "markdown"}, &r); e != nil {
				return "", e
			}
			found := false
			for _, got := range r.Pages {
				if got.ID != p.ID {
					continue
				}
				found = true
				raw := got.Content.Markdown
				if raw == "" {
					raw = got.Inner
				}
				if raw == "" {
					raw = got.Content.Text
				}
				if raw == "" && len(got.FilePath) > 0 {
					var err error
					raw, err = savedContent(got.FilePath)
					if err != nil {
						return "", err
					}
				}
				text, e := normalizeMarkdown(raw)
				if e != nil {
					return "", e
				}
				if len(tree.Pages) > 1 {
					text = "## " + p.Title + "\n\n" + text
				}
				parts = append(parts, text)
			}
			if !found {
				return "", errors.New("智能文档返回内容缺少请求的页面")
			}
		}
		return strings.Join(parts, "\n\n"), nil
	}
	if f.Type != "word" {
		return "", fmt.Errorf("暂不支持 %s 类型，仅支持在线文档和智能文档", f.Type)
	}
	var r struct {
		Content  string          `json:"content"`
		FilePath json.RawMessage `json:"file_path"`
	}
	if e := c.call(ctx, "/doc/contents/get", map[string]string{"docid": f.DocID, "content_type": "markdown"}, &r); e != nil {
		return "", e
	}
	if r.Content == "" && len(r.FilePath) > 0 {
		var err error
		r.Content, err = savedContent(r.FilePath)
		if err != nil {
			return "", err
		}
	}
	return normalizeMarkdown(r.Content)
}

func isExcludedIMDoc(cfg *types.DataSourceConfig, externalID, fileID string) bool {
	if cfg == nil || cfg.Settings == nil {
		return false
	}
	raw, ok := cfg.Settings["excluded_external_ids"]
	if !ok || raw == nil {
		return false
	}
	match := func(v string) bool {
		v = strings.TrimSpace(v)
		if v == "" {
			return false
		}
		return (externalID != "" && (v == externalID || v == "wecom_drive:"+externalID)) ||
			(fileID != "" && (v == fileID || v == "wecom_drive:"+fileID))
	}
	switch list := raw.(type) {
	case []string:
		for _, v := range list {
			if match(v) {
				return true
			}
		}
	case []any:
		for _, item := range list {
			if s, ok := item.(string); ok && match(s) {
				return true
			}
		}
	}
	return false
}
