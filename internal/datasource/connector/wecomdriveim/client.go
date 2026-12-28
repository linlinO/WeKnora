package wecomdriveim

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/Tencent/WeKnora/internal/datasource"
)

// The gateway contract follows WecomTeam/wecom-cli. Secrets and response bodies
// must never be included in errors: gateway replies can contain identity data.
type apiClient struct {
	http                       *http.Client
	base, botID, secret, token string
	throttle                   func(context.Context) error
	sleep                      func(context.Context, time.Duration) error
	quotaExhausted             bool
	docDailyQuotaExhausted     bool
}

var botLimiters sync.Map

func waitContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type apiError struct{ code int }

func (e apiError) Error() string {
	switch e.code {
	case 850005:
		return "企业微信调用频次或额度达到上限（850005），已等待重试仍未恢复，请稍后重新同步；无需重复授权"
	case 850003:
		return "企业微信能力授权已过期或不可用（850003），请在所选机器人的授权管理中续期对应的微盘或文档读取能力"
	case 640008:
		return "机器人创建者暂未加入该在线文档（640008），请用机器人授权账号在企业微信打开/加入文档后重试"
	case 640459:
		return "当前用户通过机器人获取在线文档内容已超过当日最大次数限制（640459），请次日配额重置后重试"
	case 851008:
		return "企业微信权限不足，请为所选机器人授权微盘搜索、读取文件及在线文档读取能力（851008）"
	case 853004:
		return "企业微信授权已失效，请重新授权所选机器人（853004）"
	default:
		return fmt.Sprintf("企业微信接口返回错误码 %d，请检查机器人授权和目录访问权限", e.code)
	}
}
func newClient(botID, secret string) *apiClient {
	h := datasource.NewConnectorHTTPClient(60 * time.Second)
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("企业微信接口不允许重定向") }
	limiter, _ := botLimiters.LoadOrStore(botID, rate.NewLimiter(rate.Every(2*time.Second), 1))
	return &apiClient{http: h, base: "https://qyapi.weixin.qq.com", botID: botID, secret: secret, throttle: limiter.(*rate.Limiter).Wait}
}
func (c *apiClient) post(ctx context.Context, path string, payload any, auth bool, headers ...map[string]string) (map[string]json.RawMessage, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for _, hs := range headers {
		for k, v := range hs {
			req.Header.Set(k, v)
		}
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("无法连接企业微信接口，请检查服务器网络")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("企业微信接口 HTTP %d", resp.StatusCode)
	}
	const maxResponse = 16 << 20
	b, err = io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, errors.New("企业微信响应读取失败")
	}
	if len(b) > maxResponse {
		return nil, errors.New("企业微信响应超过 16 MB 限制")
	}
	var out map[string]json.RawMessage
	if json.Unmarshal(b, &out) != nil {
		return nil, errors.New("企业微信响应格式错误")
	}
	var code int
	_ = json.Unmarshal(out["errcode"], &code)
	if code != 0 {
		return nil, apiError{code}
	}
	return out, nil
}
func (c *apiClient) authenticate(ctx context.Context) error {
	now := time.Now()
	r := make([]byte, 8)
	if _, err := rand.Read(r); err != nil {
		return err
	}
	nonce := "cli_" + strconv.FormatInt(now.UnixMilli(), 10) + "_" + hex.EncodeToString(r)
	sig := sha256.Sum256([]byte(c.secret + c.botID + strconv.FormatInt(now.Unix(), 10) + nonce))
	out, err := c.post(ctx, "/cgi-bin/aibot/cli/get_cli_config", map[string]any{"bot_id": c.botID, "time": now.Unix(), "nonce": nonce, "signature": hex.EncodeToString(sig[:]), "bind_source": 1}, false)
	if err != nil {
		return err
	}
	_ = json.Unmarshal(out["token"], &c.token)
	if c.token == "" {
		return errors.New("企业微信未返回授权令牌，请先授权所选机器人")
	}
	return nil
}
func (c *apiClient) call(ctx context.Context, path string, payload any, out any) error {
	if c.token == "" {
		if err := c.authenticate(ctx); err != nil {
			return err
		}
	}
	var err error
	refreshed, retries := false, 0
	isDocRead := path == "/doc/contents/get" || path == "/smartpage/pages/get"
	for {
		if c.quotaExhausted {
			err = apiError{850005}
			break
		}
		if isDocRead && c.docDailyQuotaExhausted {
			err = apiError{640459}
			break
		}
		err = c.invoke(ctx, path, payload, out)
		var ae apiError
		if !errors.As(err, &ae) {
			break
		}
		if ae.code == 640459 && isDocRead {
			c.docDailyQuotaExhausted = true
			break
		}
		if ae.code == 853004 && !refreshed {
			c.token = ""
			if e := c.authenticate(ctx); e != nil {
				return e
			}
			refreshed = true
			continue
		}
		if ae.code != 850005 {
			break
		}
		if retries >= 2 {
			c.quotaExhausted = true
			break
		}
		retries++
		sleep := c.sleep
		if sleep == nil {
			sleep = waitContext
		}
		if e := sleep(ctx, time.Duration(retries)*30*time.Second); e != nil {
			return e
		}
	}
	if err != nil {
		purpose := "读取微盘文件信息"
		if path == "/disk/files/search" {
			purpose = "搜索微盘文件"
		}
		if path == "/doc/contents/get" {
			purpose = "读取在线文档正文"
		}
		if path == "/smartpage/pages/get" {
			purpose = "读取智能文档正文"
		}
		return fmt.Errorf("%s失败：%w", purpose, err)
	}
	return err
}
func (c *apiClient) invoke(ctx context.Context, path string, payload any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	requestPath := "/cli" + path
	requestBody := map[string]string{"payload": string(raw)}
	headers := map[string]string{}
	var result *string
	polling := false
	for {
		if c.throttle != nil {
			if err := c.throttle(ctx); err != nil {
				return err
			}
		}
		outer, err := c.post(ctx, requestPath, requestBody, true, headers)
		if err != nil {
			return err
		}
		var nested string
		if json.Unmarshal(outer["results_json"], &nested) != nil {
			return errors.New("企业微信响应缺少 results_json")
		}
		var inner struct {
			Result *string `json:"result"`
			Error  struct {
				Code int `json:"code"`
			} `json:"error"`
			TaskID   string `json:"taskid"`
			PollMode int    `json:"poll_mode"`
			Poll     *struct {
				Done     bool `json:"done"`
				Interval int  `json:"polling_interval_ms"`
			} `json:"long_task_poll"`
		}
		if json.Unmarshal([]byte(nested), &inner) != nil {
			return errors.New("企业微信返回无效结果")
		}
		if inner.Error.Code != 0 {
			return apiError{inner.Error.Code}
		}
		if !polling && inner.TaskID != "" {
			polling = true
			if inner.PollMode == 1 {
				headers["X-Long-Poll-TaskId"] = inner.TaskID
				requestBody = map[string]string{"payload": "{}"}
			} else {
				taskJSON, _ := json.Marshal(map[string]string{"taskid": inner.TaskID})
				pollJSON, _ := json.Marshal(map[string]string{"method": "PollClawLongTask", "payload": string(taskJSON)})
				requestPath = "/cli/task/query"
				requestBody = map[string]string{"payload": string(pollJSON)}
			}
			continue
		}
		if !polling || (inner.Poll != nil && inner.Poll.Done) {
			result = inner.Result
			break
		}
		if inner.Poll == nil {
			return errors.New("企业微信异步导出缺少进度状态")
		}
		wait := time.Duration(inner.Poll.Interval) * time.Millisecond
		if wait < time.Second {
			wait = time.Second
		}
		if wait > 10*time.Second {
			wait = 10 * time.Second
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.New("企业微信文档导出超时，请重试")
		case <-timer.C:
		}
	}
	if result == nil {
		return errors.New("企业微信未返回文档正文")
	}
	var business struct {
		Errcode int `json:"errcode"`
		Error   struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(*result), &business) != nil {
		return errors.New("企业微信返回无效正文")
	}
	if business.Errcode != 0 {
		return apiError{business.Errcode}
	}
	if business.Error.Code != 0 {
		return apiError{business.Error.Code}
	}
	if json.Unmarshal([]byte(*result), out) != nil {
		return errors.New("企业微信业务响应格式不匹配")
	}
	return nil
}
