package clarification

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEvidenceValidationExplainsUnsupportedConditions(t *testing.T) {
	sources := []string{"KE双机部署：先核对VIP是否绑定，再检查服务监听地址。"}
	facts := map[string]string{"component": "KE", "symptom": "telnet 7500端口不通"}
	for _, tc := range []struct {
		name      string
		condition Condition
		code      string
	}{
		{"unknown field", Condition{"firewall", 1, "KE双机部署"}, "unknown_condition_field"},
		{"known product", Condition{"component", 1, "KE双机部署"}, "condition_already_known"},
		{"source out of range", Condition{"deployment", 2, "KE双机部署"}, "invalid_condition_source"},
		{"short quote", Condition{"deployment", 1, "双机"}, "condition_quote_too_short"},
		{"invented quote", Condition{"deployment", 1, "集群部署才能适用"}, "condition_quote_not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ids, missing, err := ValidateEvidence(Evidence{Decision: "clarify", Conditions: []Condition{tc.condition}}, sources, facts)
			var validation *EvidenceValidationError
			require.ErrorAs(t, err, &validation)
			require.Equal(t, tc.code, validation.Code)
			require.Equal(t, 1, validation.Index)
			require.Equal(t, tc.condition.Field, validation.Field)
			require.Equal(t, tc.condition.Source, validation.Source)
			require.Empty(t, ids)
			require.Empty(t, missing)
			require.NotContains(t, err.Error(), sources[0])
			require.NotContains(t, err.Error(), facts["symptom"])
		})
	}
	_, missing, err := ValidateEvidence(Evidence{Decision: "clarify", Conditions: []Condition{{"deployment", 1, "  KE双机部署\n"}}}, sources, facts)
	require.NoError(t, err)
	require.Equal(t, []string{"deployment"}, missing)
}

func TestEvidenceDecisionsCannotMixAnswerAndClarification(t *testing.T) {
	sources := []string{"KE双机部署适用，Linux环境下执行。"}
	condition := Condition{"deployment", 1, "KE双机部署适用"}
	for _, tc := range []struct {
		evidence Evidence
		code     string
	}{
		{Evidence{Decision: "other"}, "invalid_decision"},
		{Evidence{Decision: "answer", Matches: []int{2}}, "invalid_match_source"},
		{Evidence{Decision: "answer"}, "missing_matches"},
		{Evidence{Decision: "clarify"}, "missing_conditions"},
		{Evidence{Decision: "answer", Matches: []int{1}, Conditions: []Condition{condition}}, "unexpected_conditions"},
		{Evidence{Decision: "no_match", Conditions: []Condition{condition}}, "unexpected_conditions"},
		{Evidence{Decision: "no_match", Matches: []int{1}}, "unexpected_matches"},
		{Evidence{Decision: "clarify", Matches: []int{1}, Conditions: []Condition{condition}}, "unexpected_matches"},
		{Evidence{Decision: "clarify", Conditions: []Condition{condition, {"environment", 1, "Linux环境下执行"}, {"version", 1, "KE双机部署适用"}}}, "too_many_conditions"},
	} {
		t.Run(tc.code+tc.evidence.Decision, func(t *testing.T) {
			_, _, err := ValidateEvidence(tc.evidence, sources, nil)
			var validation *EvidenceValidationError
			require.ErrorAs(t, err, &validation)
			require.Equal(t, tc.code, validation.Code)
		})
	}
	ids, missing, err := ValidateEvidence(Evidence{Decision: "no_match"}, sources, nil)
	require.NoError(t, err)
	require.Empty(t, ids)
	require.Empty(t, missing)
	ids, _, err = ValidateEvidence(Evidence{Decision: "answer", Matches: []int{1, 1}}, sources, nil)
	require.NoError(t, err)
	require.Equal(t, []int{0}, ids)
}

func TestVersionClarificationDoesNotAssumeAnUpgrade(t *testing.T) {
	reply := Reply([]string{"version"}, 1, true)
	require.Contains(t, reply, "当前产品或服务的具体版本")
	require.NotContains(t, reply, "升级")
}
