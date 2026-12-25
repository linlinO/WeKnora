package tools

import (
	"encoding/json"
	"testing"

	"github.com/Tencent/WeKnora/internal/agent/policy"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
)

func TestOpsToolsDeclareRiskProbeAndAllowedInReadOnly(t *testing.T) {
	toolsToCheck := []struct {
		name string
		risk policy.Risk
	}{
		{ToolOpsPreflightTriage, NewOpsPreflightTriageTool(nil).Risk()},
		{ToolOpsReadonlySSH, NewOpsReadonlySSHTool(nil).Risk()},
		{ToolOpsReportKBConflict, NewOpsReportKBConflictTool(nil, "kb-1").Risk()},
	}

	readOnlyRules := policy.Rules{Level: types.AssistantAccessReadOnly}
	for _, tc := range toolsToCheck {
		declared, ok := OpsToolRisk(tc.name)
		require.True(t, ok, tc.name)
		require.Equal(t, policy.RiskProbe, declared, tc.name)
		require.Equal(t, policy.RiskProbe, tc.risk, tc.name)
		require.True(t, policy.Offered(types.AssistantAccessReadOnly, tc.risk), "%s should be offered in read_only", tc.name)
		require.Equal(t, policy.Allow, policy.Decide(policy.Action{Risk: tc.risk}, readOnlyRules), "%s should be allowed without approval in read_only", tc.name)
	}

	// Write/destructive tools remain withheld & denied in read_only.
	require.False(t, policy.Offered(types.AssistantAccessReadOnly, policy.RiskWrite))
	require.Equal(t, policy.Deny, policy.Decide(policy.Action{Risk: policy.RiskWrite}, readOnlyRules))
}

func TestOpsReportKBConflictSchemaOmitsKnowledgeBaseID(t *testing.T) {
	tool := NewOpsReportKBConflictTool(nil, "kb-single")
	var schema struct {
		Properties map[string]any `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(tool.Parameters(), &schema))
	_, hasKBParam := schema.Properties["knowledge_base_id"]
	require.False(t, hasKBParam, "knowledge_base_id must be removed from tool schema per D2 (§3.9)")
	require.Contains(t, schema.Properties, "conflict_summary")
	require.Contains(t, schema.Properties, "live_evidence")
}
