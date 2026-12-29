package handler

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/clisidecar"
	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

const cliAllowOnlineLoginSettingKey = "cli.allow_online_login"

func canManageCLIBridge(ctx context.Context) bool {
	return types.IsSystemAdminFromContext(ctx) ||
		types.CallerFromContext(ctx).Role.HasPermission(types.TenantRoleAdmin)
}

// CLIBridgeHandler proxies admin CLI sidecar status, model discovery,
// configurable online login flows, and connection tests.
type CLIBridgeHandler struct {
	client         *clisidecar.Client
	systemSettings interfaces.SystemSettingService
}

// NewCLIBridgeHandler creates a CLIBridgeHandler using env-configured sidecar client.
func NewCLIBridgeHandler(systemSettings interfaces.SystemSettingService) *CLIBridgeHandler {
	return &CLIBridgeHandler{
		client:         clisidecar.NewClientFromEnv(),
		systemSettings: systemSettings,
	}
}

func (h *CLIBridgeHandler) envAllowOnlineLogin() bool {
	return clisidecar.EnvAllowsOnlineLogin()
}

func (h *CLIBridgeHandler) settingAllowOnlineLogin(ctx context.Context) bool {
	if h.systemSettings == nil {
		return h.envAllowOnlineLogin()
	}
	return h.systemSettings.GetBool(ctx, cliAllowOnlineLoginSettingKey, "WEKNORA_CLI_ALLOW_ONLINE_LOGIN", false)
}

func (h *CLIBridgeHandler) ensureOnlineLoginAllowed(ctx context.Context, sidecarAllowed bool) error {
	if !h.envAllowOnlineLogin() {
		return errors.NewForbiddenError("CLI online login is disabled by server environment (WEKNORA_CLI_ALLOW_ONLINE_LOGIN=false)")
	}
	if !h.settingAllowOnlineLogin(ctx) {
		return errors.NewForbiddenError("CLI online login is currently turned off in system settings")
	}
	if !sidecarAllowed {
		return errors.NewForbiddenError("CLI online login is disabled on sidecar (CLI_SIDECAR_ALLOW_ONLINE_LOGIN=false)")
	}
	return nil
}

// GetStatus returns sidecar reachability, online login gate states, and provider statuses.
func (h *CLIBridgeHandler) GetStatus(c *gin.Context) {
	ctx := c.Request.Context()
	envAllow := h.envAllowOnlineLogin()
	settingAllow := h.settingAllowOnlineLogin(ctx)
	canManage := canManageCLIBridge(ctx)

	if h.client == nil {
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data": gin.H{
				"configured":                   false,
				"reachable":                    false,
				"env_allow_online_login":       envAllow,
				"setting_allow_online_login":   settingAllow,
				"sidecar_allow_online_login":   false,
				"effective_allow_online_login": false,
				"can_manage_auth":              canManage,
				"providers":                    []clisidecar.ProviderStatus{},
				"error":                        "WEKNORA_CLI_SIDECAR_URL is not configured",
			},
		})
		return
	}

	st, err := h.client.Status(ctx)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data": gin.H{
				"configured":                   true,
				"reachable":                    false,
				"env_allow_online_login":       envAllow,
				"setting_allow_online_login":   settingAllow,
				"sidecar_allow_online_login":   false,
				"effective_allow_online_login": false,
				"can_manage_auth":              canManage,
				"providers":                    []clisidecar.ProviderStatus{},
				"error":                        err.Error(),
			},
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"configured":                   true,
			"reachable":                    true,
			"version":                      st.Version,
			"env_allow_online_login":       envAllow,
			"setting_allow_online_login":   settingAllow,
			"sidecar_allow_online_login":   st.AllowOnlineLogin,
			"effective_allow_online_login": envAllow && settingAllow && st.AllowOnlineLogin,
			"can_manage_auth":              canManage,
			"providers":                    st.Providers,
		},
	})
}

// ListModels returns available models discovered for a CLI provider.
func (h *CLIBridgeHandler) ListModels(c *gin.Context) {
	ctx := c.Request.Context()
	if h.client == nil {
		_ = c.Error(errors.NewBadRequestError("CLI sidecar is not configured"))
		return
	}
	provider := strings.TrimSpace(c.Query("provider"))
	if !clisidecar.IsValidProvider(provider) {
		_ = c.Error(errors.NewBadRequestError("invalid CLI provider (allowed: codex, agy, claude)"))
		return
	}
	resp, err := h.client.ListModels(ctx, provider)
	if err != nil {
		_ = c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    resp,
	})
}

// UpdateSettings toggles runtime cli.allow_online_login (workspace Admin/Owner or SystemAdmin).
func (h *CLIBridgeHandler) UpdateSettings(c *gin.Context) {
	ctx := c.Request.Context()
	if !canManageCLIBridge(ctx) {
		_ = c.Error(errors.NewForbiddenError("only workspace administrators or owners can update CLI settings"))
		return
	}
	var req struct {
		AllowOnlineLogin bool `json:"allow_online_login"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		_ = c.Error(errors.NewBadRequestError("invalid JSON payload"))
		return
	}
	if h.systemSettings == nil {
		_ = c.Error(errors.NewInternalServerError("system settings service is unavailable"))
		return
	}
	if _, err := h.systemSettings.Update(ctx, cliAllowOnlineLoginSettingKey, req.AllowOnlineLogin); err != nil {
		_ = c.Error(errors.NewInternalServerError(err.Error()))
		return
	}
	logger.Infof(ctx, "[CLIBridge] SystemAdmin updated %s=%v", cliAllowOnlineLoginSettingKey, req.AllowOnlineLogin)
	h.GetStatus(c)
}

// StartLogin initiates a headless online login flow on the sidecar (workspace Admin/Owner or SystemAdmin).
func (h *CLIBridgeHandler) StartLogin(c *gin.Context) {
	ctx := c.Request.Context()
	if !canManageCLIBridge(ctx) {
		_ = c.Error(errors.NewForbiddenError("only workspace administrators or owners can manage CLI logins"))
		return
	}
	if h.client == nil {
		_ = c.Error(errors.NewBadRequestError("CLI sidecar is not configured"))
		return
	}
	st, err := h.client.Status(ctx)
	if err != nil {
		_ = c.Error(errors.NewBadRequestError("CLI sidecar unreachable: " + err.Error()))
		return
	}
	if err := h.ensureOnlineLoginAllowed(ctx, st.AllowOnlineLogin); err != nil {
		_ = c.Error(err)
		return
	}
	var req clisidecar.StartLoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		_ = c.Error(errors.NewBadRequestError("invalid JSON payload"))
		return
	}
	snap, err := h.client.StartLogin(ctx, req)
	if err != nil {
		_ = c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	logger.Infof(ctx, "[CLIBridge] Login started: provider=%s mode=%s flow=%s", snap.Provider, snap.Mode, snap.FlowID)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": snap})
}

// SubmitCode submits a pasted auth code or setup-token (workspace Admin/Owner or SystemAdmin).
func (h *CLIBridgeHandler) SubmitCode(c *gin.Context) {
	ctx := c.Request.Context()
	if !canManageCLIBridge(ctx) {
		_ = c.Error(errors.NewForbiddenError("only workspace administrators or owners can manage CLI logins"))
		return
	}
	if h.client == nil {
		_ = c.Error(errors.NewBadRequestError("CLI sidecar is not configured"))
		return
	}
	st, err := h.client.Status(ctx)
	if err != nil {
		_ = c.Error(errors.NewBadRequestError("CLI sidecar unreachable: " + err.Error()))
		return
	}
	if err := h.ensureOnlineLoginAllowed(ctx, st.AllowOnlineLogin); err != nil {
		_ = c.Error(err)
		return
	}
	var req clisidecar.SubmitCodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		_ = c.Error(errors.NewBadRequestError("invalid JSON payload"))
		return
	}
	snap, err := h.client.SubmitCode(ctx, req)
	if err != nil {
		_ = c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	// Never log req.Code.
	logger.Infof(ctx, "[CLIBridge] Login code submitted: provider=%s flow=%s state=%s", snap.Provider, snap.FlowID, snap.State)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": snap})
}

// CancelLogin cancels an active login flow (workspace Admin/Owner or SystemAdmin).
func (h *CLIBridgeHandler) CancelLogin(c *gin.Context) {
	ctx := c.Request.Context()
	if !canManageCLIBridge(ctx) {
		_ = c.Error(errors.NewForbiddenError("only workspace administrators or owners can manage CLI logins"))
		return
	}
	if h.client == nil {
		_ = c.Error(errors.NewBadRequestError("CLI sidecar is not configured"))
		return
	}
	var req clisidecar.ProviderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		_ = c.Error(errors.NewBadRequestError("invalid JSON payload"))
		return
	}
	if err := h.client.CancelLogin(ctx, req.Provider); err != nil {
		_ = c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// Logout signs out a CLI provider on the sidecar (workspace Admin/Owner or SystemAdmin; always allowed to revoke creds).
func (h *CLIBridgeHandler) Logout(c *gin.Context) {
	ctx := c.Request.Context()
	if !canManageCLIBridge(ctx) {
		_ = c.Error(errors.NewForbiddenError("only workspace administrators or owners can manage CLI logins"))
		return
	}
	if h.client == nil {
		_ = c.Error(errors.NewBadRequestError("CLI sidecar is not configured"))
		return
	}
	var req clisidecar.ProviderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		_ = c.Error(errors.NewBadRequestError("invalid JSON payload"))
		return
	}
	if _, err := h.client.Logout(ctx, req.Provider); err != nil {
		_ = c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	logger.Infof(ctx, "[CLIBridge] Logout completed: provider=%s", req.Provider)
	h.GetStatus(c)
}

// TestConnection runs a lightweight end-to-end completion probe through the sidecar.
func (h *CLIBridgeHandler) TestConnection(c *gin.Context) {
	ctx := c.Request.Context()
	if h.client == nil {
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data": gin.H{
				"available": false,
				"message":   "CLI sidecar is not configured (WEKNORA_CLI_SIDECAR_URL is empty)",
			},
		})
		return
	}
	var req struct {
		Provider        string `json:"provider"`
		ModelName       string `json:"model_name"`
		ReasoningEffort string `json:"reasoning_effort,omitempty"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		_ = c.Error(errors.NewBadRequestError("invalid JSON payload"))
		return
	}
	if !clisidecar.IsValidProvider(req.Provider) || strings.TrimSpace(req.ModelName) == "" {
		_ = c.Error(errors.NewBadRequestError("provider and model_name are required"))
		return
	}
	pctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	resp, err := h.client.Chat(pctx, clisidecar.ChatCompletionRequest{
		Provider:        req.Provider,
		Model:           req.ModelName,
		ReasoningEffort: req.ReasoningEffort,
		Messages:        []clisidecar.ChatMessage{{Role: "user", Content: "Reply with OK only."}},
		TimeoutSeconds:  60,
	})
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data": gin.H{
				"available": false,
				"message":   err.Error(),
			},
		})
		return
	}
	reply := ""
	if len(resp.Choices) > 0 {
		reply = strings.TrimSpace(resp.Choices[0].Message.Content)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"available": true,
			"message":   reply,
		},
	})
}
