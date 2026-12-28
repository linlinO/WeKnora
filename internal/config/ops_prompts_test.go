package config

import (
	"path/filepath"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
)

func TestLoadOpsPromptTemplatesFromYAMLAndResolve(t *testing.T) {
	pt, err := loadPromptTemplates(filepath.Join("..", "..", "config"))
	require.NoError(t, err)
	require.NotNil(t, pt)
	require.GreaterOrEqual(t, len(pt.OpsPrompts), 2)

	qaTmpl := FindTemplateByID(pt, "ops_qa_only")
	require.NotNil(t, qaTmpl)
	require.Contains(t, qaTmpl.Content, "知识库问答助手")

	rdTmpl := FindTemplateByID(pt, "ops_remote_debug")
	require.NotNil(t, rdTmpl)
	require.Contains(t, rdTmpl.Content, "{{ops_context}}")
	require.Contains(t, rdTmpl.Content, "ops_report_kb_conflict")

	cfg := &Config{PromptTemplates: pt}
	qaAgent := &types.CustomAgent{
		Config: types.CustomAgentConfig{
			AgentMode:      types.AgentModeQuickAnswer,
			SystemPromptID: "ops_qa_only",
		},
	}
	sys, _ := cfg.ResolveCustomAgentPrompts(qaAgent)
	require.Equal(t, qaTmpl.Content, sys)

	rdAgent := &types.CustomAgent{
		Config: types.CustomAgentConfig{
			AgentMode:      types.AgentModeSmartReasoning,
			SystemPromptID: "ops_remote_debug",
		},
	}
	sysRD, _ := cfg.ResolveCustomAgentPrompts(rdAgent)
	require.Equal(t, rdTmpl.Content, sysRD)
}
