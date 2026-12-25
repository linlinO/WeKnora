package langfuse

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTraceMergeMetadataPreservesStartAndFinishKeys(t *testing.T) {
	tr := &Trace{
		ID: "trace-1",
		metadata: map[string]interface{}{
			"request_id": "req-123",
		},
	}

	tr.MergeMetadata(map[string]interface{}{
		"agent_id":      "agent-1",
		"config_sha256": "cfg-hash-abc",
		"prompt_sha256": "prompt-hash-def",
		"config_refs": map[string]interface{}{
			"ops_mode": "remote_debug",
		},
	})

	require.Equal(t, "req-123", tr.metadata["request_id"])
	require.Equal(t, "agent-1", tr.metadata["agent_id"])
	require.Equal(t, "cfg-hash-abc", tr.metadata["config_sha256"])
	require.Equal(t, "prompt-hash-def", tr.metadata["prompt_sha256"])
	require.NotNil(t, tr.metadata["config_refs"])

	// Nil/disabled trace MergeMetadata must be a safe no-op.
	var nilTrace *Trace
	nilTrace.MergeMetadata(map[string]interface{}{"k": "v"})

	ctx := withTrace(context.Background(), tr)
	got, ok := TraceFromContext(ctx)
	require.True(t, ok)
	require.Equal(t, "cfg-hash-abc", got.metadata["config_sha256"])
}
