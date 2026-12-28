package service

import (
	"context"
	"slices"
	"strings"

	"github.com/Tencent/WeKnora/internal/agent/policy"
	"github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
)

// registerOpsInspectTools registers ops_inspect tools through the unified policy.Offered
// check and §3.5 runtime preconditions:
//   - Legacy OpsPolicy flags (EnableReadonlySSH / EnableKBConflictReport) expand into
//     candidate ops tool names alongside any explicit AllowedTools entries.
//   - Every ops tool declares policy.RiskProbe (D5) and is checked against policy.Offered(AccessLevel, Risk).
//   - ops_preflight_triage / ops_readonly_ssh require an active TurnContext with a bound NPC endpoint
//     (so standalone Web sessions that have not passed the gate never expose SSH tools).
//   - ops_report_kb_conflict requires an active gated TurnContext and exactly 1 bound KB on the agent (D2 / §3.9).
//
// Code-level read-only SSH safety enforcement (sshguard) is always active inside the tools.
func (s *agentService) registerOpsInspectTools(ctx context.Context, registry *tools.ToolRegistry, cfg *types.AgentConfig) {
	if s == nil || s.opsInspectService == nil || cfg == nil {
		return
	}
	opsPol := opsinspect.ResolvePolicy(cfg.OpsMode, cfg.OpsPolicy)
	candidates := make([]string, 0, 3)
	addCandidate := func(name string) {
		if !slices.Contains(candidates, name) {
			candidates = append(candidates, name)
		}
	}
	for _, name := range cfg.AllowedTools {
		if _, isOps := tools.OpsToolRisk(name); isOps {
			addCandidate(name)
		}
	}
	for _, name := range types.ExpandCapabilityPackTools(cfg.CapabilityPackIDs) {
		if _, isOps := tools.OpsToolRisk(name); isOps {
			addCandidate(name)
		}
	}
	if opsPol.Enabled {
		if opsPol.EnableReadonlySSH {
			addCandidate(tools.ToolOpsPreflightTriage)
			addCandidate(tools.ToolOpsReadonlySSH)
		}
		if opsPol.EnableKBConflictReport {
			addCandidate(tools.ToolOpsReportKBConflict)
		}
	}
	if len(candidates) == 0 {
		return
	}

	tc := opsinspect.TurnContextFromContext(ctx)
	hasBoundEndpoint := tc != nil && tc.Context != nil && strings.TrimSpace(tc.Context.Endpoint) != ""
	hasGatedContext := tc != nil && tc.Context != nil &&
		(tc.Context.ONES.HasContext() || strings.TrimSpace(tc.Context.Endpoint) != "")

	agentKBScope := types.CustomAgentConfig{
		KBSelectionMode: cfg.KBSelectionMode,
		KnowledgeBases:  cfg.ConfiguredKnowledgeBases,
	}
	if agentKBScope.KBSelectionMode == "" && len(cfg.ConfiguredKnowledgeBases) == 0 && len(cfg.KnowledgeBases) == 1 {
		// Fallback for minimal unit tests that build AgentConfig directly without KBSelectionMode.
		agentKBScope.KBSelectionMode = "selected"
		agentKBScope.KnowledgeBases = cfg.KnowledgeBases
	}
	singleKBID, hasSingleKB := opsinspect.SingleConflictTargetKBID(agentKBScope)

	var registered []string
	for _, name := range candidates {
		risk, ok := tools.OpsToolRisk(name)
		if !ok {
			continue
		}
		if !policy.Offered(cfg.AssistantAccess, risk) {
			logger.Infof(ctx, "Skipping %s: withheld by access_level=%s risk=%s", name, cfg.AssistantAccess, risk)
			continue
		}
		switch name {
		case tools.ToolOpsPreflightTriage:
			if !hasBoundEndpoint {
				logger.Infof(ctx, "Skipping %s: no gated TurnContext with bound NPC endpoint", name)
				continue
			}
			registry.RegisterTool(tools.NewOpsPreflightTriageTool(s.opsInspectService))
			registered = append(registered, name)
		case tools.ToolOpsReadonlySSH:
			if !hasBoundEndpoint {
				logger.Infof(ctx, "Skipping %s: no gated TurnContext with bound NPC endpoint", name)
				continue
			}
			registry.RegisterTool(tools.NewOpsReadonlySSHTool(s.opsInspectService))
			registered = append(registered, name)
		case tools.ToolOpsReportKBConflict:
			if !hasGatedContext {
				logger.Infof(ctx, "Skipping %s: no gated ops TurnContext in this session", name)
				continue
			}
			if !hasSingleKB {
				logger.Warnf(ctx, "Skipping %s: agent must bind exactly 1 selected KB (kb_selection_mode=%q, configured_kbs=%d)",
					name, agentKBScope.KBSelectionMode, len(agentKBScope.KnowledgeBases))
				continue
			}
			registry.RegisterTool(tools.NewOpsReportKBConflictTool(s.opsInspectService, singleKBID))
			registered = append(registered, name)
		}
	}
	if len(registered) > 0 {
		logger.Infof(ctx, "Registered ops_inspect tools (%v) for preset=%s access_level=%s",
			registered, opsPol.Preset, cfg.AssistantAccess)
	}
}
