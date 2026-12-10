package openaicompletions

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/models/api"
	"github.com/stretchr/testify/require"
)

func TestExplicitZeroTemperaturePreservesProviderConstraints(t *testing.T) {
	for _, tc := range []struct {
		name   string
		opts   *api.Options
		mutate func(*Config)
		want   any
	}{
		{name: "unset", opts: &api.Options{}},
		{name: "explicit zero", opts: &api.Options{TemperatureSet: true}, want: float64(0)},
		{name: "existing positive", opts: &api.Options{Temperature: 0.1}, want: 0.1},
		{name: "unsupported", opts: &api.Options{TemperatureSet: true}, mutate: func(c *Config) { c.Settings.SupportsTemperature = false }},
		{name: "fixed provider", opts: &api.Options{TemperatureSet: true}, mutate: func(c *Config) { one := 1.0; c.Settings.FixedTemperature = &one }, want: 1.0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := bodyJSON(t, newClient(t, tc.mutate), conversation, tc.opts, false)
			if tc.want == nil {
				require.NotContains(t, got, "temperature")
			} else {
				require.Equal(t, tc.want, got["temperature"])
			}
		})
	}
}
