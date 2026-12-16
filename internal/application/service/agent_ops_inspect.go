package service

import (
	"context"

	"github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
)

// registerOpsInspectTools attaches the read-only SSH inspection and KB conflict
// reporting tools exclusively to agents configured with ops_mode == "remote_debug".
func (s *agentService) registerOpsInspectTools(ctx context.Context, registry *tools.ToolRegistry, cfg *types.AgentConfig) {
	if s == nil || s.opsInspectService == nil || cfg == nil {
		return
	}
	if opsinspect.NormalizeOpsMode(cfg.OpsMode) != opsinspect.OpsModeRemoteDebug {
		return
	}
	registry.RegisterTool(tools.NewOpsPreflightTriageTool(s.opsInspectService))
	registry.RegisterTool(tools.NewOpsReadonlySSHTool(s.opsInspectService))
	registry.RegisterTool(tools.NewOpsReportKBConflictTool(s.opsInspectService))
	logger.Infof(ctx, "Registered ops_inspect remote_debug tools (preflight, readonly_ssh, report_kb_conflict)")
}
