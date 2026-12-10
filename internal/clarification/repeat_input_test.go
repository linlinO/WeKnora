package clarification

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRepeatInputRepairsLegacyContextAndKeepsCorrections(t *testing.T) {
	query := "KE双机切换后VIP正常，telnet 7500端口不通"
	legacy := query + strings.Repeat("\n补充："+query, 3)
	assessment := Assessment{Mode: "incident", Relation: "continue"}
	input, facts, missing, err := ValidateAssessment(assessment, query+"  ", legacy, map[string]string{"component": "KE", "symptom": "telnet 7500端口不通"})
	require.NoError(t, err)
	require.Equal(t, query, input)
	require.Empty(t, missing)
	require.Equal(t, "KE", facts["component"])
	require.True(t, IsRepeatedInput(query, legacy))
	require.False(t, IsRepeatedInput("7500端口现在已恢复", legacy))
	input, _, _, err = ValidateAssessment(assessment, "7500端口现在已恢复", legacy)
	require.NoError(t, err)
	require.Equal(t, query+"\n补充：7500端口现在已恢复", input)
	require.Equal(t, "KE，端口不通\n补充：KE，端口正常", NormalizeIncidentInput("KE，端口不通\n补充：KE，端口正常"))
	correction := query + "\n补充：版本5.0\n补充：版本6.0"
	require.False(t, IsRepeatedInput("版本5.0", correction), "reverting an earlier fact is new information")
	input, facts, _, err = ValidateAssessment(Assessment{Mode: "incident", Relation: "continue", Facts: map[string]string{"version": "5.0"}}, "版本5.0", correction, map[string]string{"version": "6.0"})
	require.NoError(t, err)
	require.Equal(t, correction+"\n补充：版本5.0", input)
	require.Equal(t, input, NormalizeIncidentInput(input))
	require.Equal(t, "5.0", facts["version"])
}
