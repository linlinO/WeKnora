package openairesponses

import (
	"github.com/Tencent/WeKnora/internal/models/api"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestExplicitZeroTemperature(t *testing.T) {
	c := newTestClient(t, nil, false)
	body, err := c.BuildRequestBody([]api.Message{{Role: "user", Content: "hi"}}, &api.Options{TemperatureSet: true}, false)
	require.NoError(t, err)
	require.Equal(t, float64(0), roundTrip(t, body)["temperature"])
}
