package googlegenai

import (
	"github.com/Tencent/WeKnora/internal/models/api"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestExplicitZeroTemperature(t *testing.T) {
	c := newTestClient(t, "https://generativelanguage.googleapis.com", nil)
	body, err := c.BuildRequestBody([]api.Message{{Role: "user", Content: "hi"}}, &api.Options{TemperatureSet: true}, false)
	require.NoError(t, err)
	got := normalize(t, body).(map[string]any)
	require.Equal(t, float64(0), got["generationConfig"].(map[string]any)["temperature"])
}
