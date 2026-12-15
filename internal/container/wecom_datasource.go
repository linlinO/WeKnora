package container

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Tencent/WeKnora/internal/datasource"
	"github.com/Tencent/WeKnora/internal/datasource/connector/wecomdriveim"
	"github.com/Tencent/WeKnora/internal/im"
	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

func initConnectedDataSourceRegistry(db *gorm.DB) (*datasource.ConnectorRegistry, error) {
	registry, err := initConnectorRegistry()
	if err != nil {
		return nil, err
	}
	err = registry.Register(wecomdriveim.NewConnector(func(ctx context.Context, id string) (string, string, error) {
		tenantID, _ := ctx.Value(types.TenantIDContextKey).(uint64)
		if tenantID == 0 {
			return "", "", errors.New("企业微信连接缺少工作空间上下文")
		}
		var channel im.IMChannel
		if db.WithContext(ctx).Where("id = ? AND tenant_id = ? AND platform = ? AND mode = ? AND enabled = ?", id, tenantID, "wecom", "websocket", true).First(&channel).Error != nil {
			return "", "", errors.New("所选企业微信连接不可用，请检查工作空间、启用状态和连接方式")
		}
		var creds map[string]any
		if json.Unmarshal(channel.Credentials, &creds) != nil {
			return "", "", errors.New("企业微信机器人凭据格式错误")
		}
		botID, _ := creds["bot_id"].(string)
		secret, _ := creds["bot_secret"].(string)
		if botID == "" || secret == "" {
			return "", "", errors.New("请在企业微信渠道设置中补全机器人 ID 和 Secret")
		}
		return botID, secret, nil
	}))
	return registry, err
}
