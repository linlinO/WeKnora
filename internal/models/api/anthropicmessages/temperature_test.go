package anthropicmessages

import (
	"github.com/Tencent/WeKnora/internal/models/api"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestExplicitZeroTemperature(t *testing.T) {
	c := newClient(t, "https://api.anthropic.com/v1", nil)
	body := bodyJSON(t, c, []api.Message{{Role: "user", Content: "hi"}}, &api.Options{TemperatureSet: true, TopP: 0.9}, false)
	require.Equal(t, float64(0), body["temperature"])
	require.NotContains(t, body, "top_p")
}
