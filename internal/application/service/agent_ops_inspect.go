package service

import (
	"context"

	"github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
)

// registerOpsInspectTools attaches the read-only SSH inspection and KB conflict
// reporting tools according to the agent's resolved OpsPolicy.
// Code-level read-only SSH safety enforcement (sshguard) is always active inside the tools.
func (s *agentService) registerOpsInspectTools(ctx context.Context, registry *tools.ToolRegistry, cfg *types.AgentConfig) {
	if s == nil || s.opsInspectService == nil || cfg == nil {
		return
	}
	policy := opsinspect.ResolvePolicy(cfg.OpsMode, cfg.OpsPolicy)
	if !policy.Enabled {
		return
	}
	var registered []string
	if policy.EnableReadonlySSH {
		registry.RegisterTool(tools.NewOpsPreflightTriageTool(s.opsInspectService))
		registry.RegisterTool(tools.NewOpsReadonlySSHTool(s.opsInspectService))
		registered = append(registered, "preflight", "readonly_ssh")
	}
	if policy.EnableKBConflictReport {
		registry.RegisterTool(tools.NewOpsReportKBConflictTool(s.opsInspectService))
		registered = append(registered, "report_kb_conflict")
	}
	if len(registered) > 0 {
		logger.Infof(ctx, "Registered ops_inspect tools (%v) for preset=%s", registered, policy.Preset)
	}
}
